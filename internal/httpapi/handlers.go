package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/time/rate"

	"github.com/decimo/shrike/internal/anticheat"
	"github.com/decimo/shrike/internal/auth"
	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/flag"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/preflight"
	"github.com/decimo/shrike/internal/realtime"
	"github.com/decimo/shrike/internal/round"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/submission"
)

const sessionCookieName = "shrike_session"

type Handlers struct {
	cfg  config.Config
	log  *slog.Logger
	pool *pgxpool.Pool
	q    *db.Queries

	preflight preflight.Runner
	gameboxes *gamebox.Service
	rounds    *round.Engine
	hub       *realtime.Hub

	submissions      *submission.Service
	alerts           *anticheat.Service
	flags            *flag.Keyring
	submitLimiter    *keyedLimiter
	batchFlagLimiter *keyedLimiter
	selfResetLimiter *keyedLimiter
	wsConns          *connTracker

	loginLimiter *keyedLimiter
	dummyHash    string

	// 登录限流的两个维度：按 IP 与按 IP + 用户名。字段化是为了让测试能把令牌桶
	// 固定成确定值，不必依赖 argon2 的实际耗时刚好落在补充速率之内。
	loginPerIPRate   rate.Limit
	loginPerIPBurst  int
	loginPerKeyRate  rate.Limit
	loginPerKeyBurst int
}

func newHandlers(deps Deps) *Handlers {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	// 未知用户的登录也要付出一次 argon2 校验的代价，否则响应时间会泄露账号是否存在。
	dummy, err := auth.HashPassword("dummy-password-for-timing-equalization")
	if err != nil {
		logger.Error("dummy password hash for login timing equalization failed", "error", err)
	}
	// Deps.Preflight is authoritative when set; otherwise fill in from the
	// common deps so handlers built in tests still resolve configuration.
	pf := deps.Preflight
	if pf.Queries == nil {
		pf.Queries = deps.Queries
	}
	if pf.PublicHost == "" {
		pf.PublicHost = deps.Cfg.PublicHost
	}
	if pf.CheckerDir == "" {
		pf.CheckerDir = deps.Cfg.CheckerDir
	}
	cfg := deps.Cfg
	if cfg.CheckerDir == "" {
		cfg.CheckerDir = pf.CheckerDir
	}
	return &Handlers{
		cfg: cfg, log: logger, pool: deps.Pool, q: deps.Queries,
		preflight:        pf,
		gameboxes:        deps.Gameboxes,
		rounds:           deps.Rounds,
		hub:              deps.Hub,
		submissions:      deps.Submissions,
		alerts:           deps.Alerts,
		flags:            deps.Flags,
		submitLimiter:    newKeyedLimiter(),
		batchFlagLimiter: newKeyedLimiter(),
		selfResetLimiter: newKeyedLimiter(),
		wsConns:          newConnTracker(),
		loginLimiter:     newKeyedLimiter(), dummyHash: dummy,
		loginPerIPRate:   rate.Limit(loginIPAttemptsPerMinute / 60.0),
		loginPerIPBurst:  loginIPAttemptsPerMinute,
		loginPerKeyRate:  rate.Limit(loginAttemptsPerMinute / 60.0),
		loginPerKeyBurst: loginAttemptsPerMinute,
	}
}

type SessionUser struct {
	UserID    int64
	Username  string
	Role      string
	Disabled  bool
	SessionID []byte
	CSRFToken string
}

type ctxKey int

const sessionKey ctxKey = iota

func sessionFrom(ctx context.Context) (SessionUser, bool) {
	v, ok := ctx.Value(sessionKey).(SessionUser)
	return v, ok
}

// clientIP 返回请求的真实来源地址，供限流键与会话/审计记录使用。
// 只有显式信任反向代理时才读 X-Forwarded-For，且只取最右侧的合法地址：
// 那是边缘代理追加的一跳，左侧的值全部可由客户端伪造。X-Real-IP 与
// True-Client-IP 在任何配置下都不采信，它们不由我们的 Caddy 写入。
func (h *Handlers) clientIP(r *http.Request) string {
	if h.cfg.TrustProxy {
		if ip := rightmostForwardedIP(r.Header.Values("X-Forwarded-For")); ip != "" {
			return ip
		}
	}
	return remoteIP(r)
}

func rightmostForwardedIP(values []string) string {
	for i := len(values) - 1; i >= 0; i-- {
		parts := strings.Split(values[i], ",")
		for j := len(parts) - 1; j >= 0; j-- {
			candidate := strings.TrimSpace(parts[j])
			if candidate == "" {
				continue
			}
			if ip := net.ParseIP(candidate); ip != nil {
				return ip.String()
			}
		}
	}
	return ""
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (h *Handlers) audit(r *http.Request, actor *int64, action, targetType, targetID string, detail any) {
	raw, err := json.Marshal(detail)
	if err != nil {
		h.log.Warn("audit detail marshal failed", "action", action, "error", err)
		raw = []byte(`{"error":"detail_marshal_failed"}`)
	}
	var actorID pgtype.Int8
	if actor != nil {
		actorID = pgtype.Int8{Int64: *actor, Valid: true}
	}
	if err := h.q.InsertAuditLog(r.Context(), db.InsertAuditLogParams{
		ActorUserID: actorID,
		Action:      action,
		TargetType:  pgtype.Text{String: targetType, Valid: targetType != ""},
		TargetID:    pgtype.Text{String: targetID, Valid: targetID != ""},
		Detail:      raw,
		Ip:          h.clientIP(r),
	}); err != nil {
		h.log.Error("audit log insert failed", "action", action, "error", err)
	}
}

// auditEvent records a write against one event. Audit failures are logged but
// never fail the request: the user's change already happened at that point.
func (h *Handlers) auditEvent(r *http.Request, actor *int64, eventID int64, action string, detail any) {
	raw, err := json.Marshal(detail)
	if err != nil {
		h.log.Warn("event audit detail marshal failed", "action", action, "error", err)
		raw = []byte(`{"error":"detail_marshal_failed"}`)
	}
	var actorID pgtype.Int8
	if actor != nil {
		actorID = pgtype.Int8{Int64: *actor, Valid: true}
	}
	if err := h.q.InsertEventAuditLog(r.Context(), db.InsertEventAuditLogParams{
		ActorUserID: actorID,
		EventID:     pgtype.Int8{Int64: eventID, Valid: eventID > 0},
		Action:      action,
		TargetType:  pgtype.Text{String: "event", Valid: true},
		TargetID:    pgtype.Text{String: strconv.FormatInt(eventID, 10), Valid: eventID > 0},
		Detail:      raw,
		Ip:          h.clientIP(r),
	}); err != nil {
		h.log.Error("event audit insert failed", "action", action, "event_id", eventID, "error", err)
	}
}

func (h *Handlers) snapshot(ctx context.Context, eventID int64, topic string) (any, error) {
	switch topic {
	case "scoreboard":
		return h.scoreboardSnapshot(ctx, eventID)
	case "round":
		return h.roundSnapshot(ctx, eventID)
	case "gameboxes":
		return h.gameboxesSnapshot(ctx, eventID)
	case "submissions":
		return h.submissionsSnapshot(ctx, eventID)
	case "bulletins":
		return h.bulletinsSnapshot(ctx, eventID)
	default:
		return nil, realtime.ErrInvalidTopic
	}
}

func (h *Handlers) roundSnapshot(ctx context.Context, eventID int64) (realtime.Round, error) {
	ev, err := h.q.GetEvent(ctx, eventID)
	if err != nil {
		return realtime.Round{}, err
	}
	out := realtime.Round{EventStatus: ev.Status}
	row, err := h.q.GetLatestRound(ctx, eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return realtime.Round{}, err
	}
	if row.Status == "running" || row.Status == "settling" {
		out.Round = roundInfoFromRow(row)
	}
	return out, nil
}

func roundInfoFromRow(row db.Round) *realtime.RoundInfo {
	return &realtime.RoundInfo{
		ID: row.ID, Seq: row.Seq, Status: row.Status,
		StartedAt: timePtr(row.StartedAt), EndedAt: timePtr(row.EndedAt), PausedAt: timePtr(row.PausedAt),
	}
}

func (h *Handlers) scoreboardSnapshot(ctx context.Context, eventID int64) (realtime.Scoreboard, error) {
	ev, err := h.q.GetEvent(ctx, eventID)
	if err != nil {
		return realtime.Scoreboard{}, err
	}
	rules, err := event.ParseRules(ev.Rules)
	if err != nil {
		rules = event.DefaultRules()
	}
	out := realtime.Scoreboard{
		Mode: rules.AttackMode, Scores: []realtime.ScoreRow{}, History: []realtime.ScorePoint{},
	}

	base := map[int64]int32{}
	previous, err := h.q.ListLatestSnapshots(ctx, eventID)
	if err != nil {
		return realtime.Scoreboard{}, err
	}
	for _, row := range previous {
		base[row.TeamID] = row.CumulativeTotal
	}

	teams, err := h.q.ListApprovedTeamsByEvent(ctx, eventID)
	if err != nil {
		return realtime.Scoreboard{}, err
	}

	attack := map[int64]int32{}
	adjustments := map[int64]int32{}
	roundRow, err := h.q.GetRunningRound(ctx, eventID)
	if err == nil {
		out.RoundSeq = roundRow.Seq
		subs, err := h.q.ListValidSubmissionsWithTarget(ctx, roundRow.ID)
		if err != nil {
			return realtime.Scoreboard{}, err
		}
		if rules.AttackMode == "split" {
			addSplitAttack(subs, attack)
		} else {
			for _, sub := range subs {
				attack[sub.SubmitterTeamID] += sub.AttackPoints
			}
		}
		adj, err := h.q.SumAdjustmentsByRound(ctx, roundRow.ID)
		if err != nil {
			return realtime.Scoreboard{}, err
		}
		for _, row := range adj {
			adjustments[row.TeamID] = row.Points
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return realtime.Scoreboard{}, err
	}

	for _, team := range teams {
		out.Scores = append(out.Scores, realtime.ScoreRow{
			TeamID: team.ID, TeamName: team.Name,
			Attack: attack[team.ID],
			Total:  base[team.ID] + attack[team.ID] + adjustments[team.ID],
		})
	}
	sort.Slice(out.Scores, func(i, j int) bool {
		if out.Scores[i].Total != out.Scores[j].Total {
			return out.Scores[i].Total > out.Scores[j].Total
		}
		return out.Scores[i].TeamName < out.Scores[j].TeamName
	})
	for i := range out.Scores {
		out.Scores[i].Rank = int32(i + 1)
	}

	history, err := h.q.ListSnapshotsByEvent(ctx, eventID)
	if err != nil {
		return realtime.Scoreboard{}, err
	}
	cutoff := int32(0)
	seenRounds := 0
	for i := len(history) - 1; i >= 0; i-- {
		seq := history[i].RoundSeq
		if i < len(history)-1 && seq == history[i+1].RoundSeq {
			continue
		}
		seenRounds++
		if seenRounds > maxHistoryRounds {
			cutoff = seq + 1
			break
		}
	}
	for _, row := range history {
		if row.RoundSeq >= cutoff {
			out.History = append(out.History, realtime.ScorePoint{
				RoundSeq: row.RoundSeq, TeamID: row.TeamID, Total: row.CumulativeTotal,
			})
		}
	}
	return out, nil
}

// maxHistoryRounds caps the scoreboard history sent to clients.
const maxHistoryRounds = 30

// addSplitAttack mirrors scoring.Settle: each victim gamebox's target points are
// shared equally between distinct submitting teams; the remainder goes to the
// earliest submission. A team's later submissions on the same box add nothing.
func addSplitAttack(subs []db.ListValidSubmissionsWithTargetRow, out map[int64]int32) {
	groups := map[int64][]db.ListValidSubmissionsWithTargetRow{}
	for _, sub := range subs {
		groups[sub.VictimGameboxID] = append(groups[sub.VictimGameboxID], sub)
	}
	for _, group := range groups {
		sort.Slice(group, func(i, j int) bool {
			if !group[i].CreatedAt.Time.Equal(group[j].CreatedAt.Time) {
				return group[i].CreatedAt.Time.Before(group[j].CreatedAt.Time)
			}
			return group[i].ID < group[j].ID
		})
		unique := map[int64]bool{}
		for _, sub := range group {
			unique[sub.SubmitterTeamID] = true
		}
		n := int32(len(unique))
		if n == 0 {
			continue
		}
		share := group[0].AttackPoints / n
		remainder := group[0].AttackPoints % n
		seen := map[int64]bool{}
		for i, sub := range group {
			if seen[sub.SubmitterTeamID] {
				continue
			}
			seen[sub.SubmitterTeamID] = true
			points := share
			if i == 0 {
				points += remainder
			}
			out[sub.SubmitterTeamID] += points
		}
	}
}

func (h *Handlers) gameboxesSnapshot(ctx context.Context, eventID int64) (realtime.Gameboxes, error) {
	out := realtime.Gameboxes{Gameboxes: []realtime.GameboxState{}}
	if h.gameboxes == nil {
		return out, nil
	}
	views, err := h.gameboxes.List(ctx, eventID)
	if err != nil {
		return out, err
	}
	for _, v := range views {
		out.Gameboxes = append(out.Gameboxes, realtime.GameboxState{
			ID: v.ID, TeamID: v.TeamID, TeamName: v.TeamName,
			TargetID: v.TargetID, TargetName: v.TargetName, Status: v.Status,
		})
	}
	row, err := h.q.GetLatestRound(ctx, eventID)
	if err == nil {
		checks, err := h.q.ListLatestCheckResults(ctx, row.ID)
		if err != nil {
			return out, err
		}
		out.Checks = make([]realtime.CheckState, 0, len(checks))
		for _, check := range checks {
			out.Checks = append(out.Checks, realtime.CheckState{
				GameboxID: check.GameboxID, Status: check.Status, CheckedAt: check.CheckedAt.Time,
			})
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	return out, nil
}

func (h *Handlers) submissionsSnapshot(ctx context.Context, eventID int64) (realtime.Submissions, error) {
	rows, err := h.q.ListRecentSubmissions(ctx, eventID)
	if err != nil {
		return realtime.Submissions{}, err
	}
	out := realtime.Submissions{Submissions: make([]realtime.Submission, 0, len(rows))}
	for _, row := range rows {
		out.Submissions = append(out.Submissions, submissionFromListRow(row))
	}
	return out, nil
}

func submissionFromRow(row db.GetSubmissionViewRow) realtime.Submission {
	return realtime.Submission{
		ID: row.ID, RoundSeq: row.RoundSeq,
		SubmitterTeamID: row.SubmitterTeamID, SubmitterTeamName: row.SubmitterTeamName,
		VictimTeamName: row.VictimTeamName, TargetName: row.TargetName,
		Points: row.Points, CreatedAt: row.CreatedAt.Time,
	}
}

func submissionFromListRow(row db.ListRecentSubmissionsRow) realtime.Submission {
	return realtime.Submission{
		ID: row.ID, RoundSeq: row.RoundSeq,
		SubmitterTeamID: row.SubmitterTeamID, SubmitterTeamName: row.SubmitterTeamName,
		VictimTeamName: row.VictimTeamName, TargetName: row.TargetName,
		Points: row.Points, CreatedAt: row.CreatedAt.Time,
	}
}

func (h *Handlers) publishSubmission(ctx context.Context, eventID, submissionID int64) {
	if h.hub == nil {
		return
	}
	row, err := h.q.GetSubmissionView(ctx, submissionID)
	if err != nil {
		h.log.Warn("publish submission failed", "event_id", eventID, "submission_id", submissionID, "error", err)
		return
	}
	h.hub.Publish(eventID, "submissions", realtime.Submissions{Submissions: []realtime.Submission{submissionFromRow(row)}})
}

func (h *Handlers) bulletinsSnapshot(ctx context.Context, eventID int64) (realtime.Bulletins, error) {
	rows, err := h.q.ListPublishedBulletins(ctx, eventID)
	if err != nil {
		return realtime.Bulletins{}, err
	}
	out := realtime.Bulletins{Bulletins: make([]realtime.Bulletin, 0, len(rows))}
	for _, row := range rows {
		out.Bulletins = append(out.Bulletins, publishedBulletinFromRow(row))
	}
	return out, nil
}
