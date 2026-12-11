package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/time/rate"

	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/submission"
)

const submitLimiterKey = "submit:"

// submitPerTeamBurst is the per-team submission budget: ten attempts per
// minute, refilled at one attempt every six seconds. Rejected attempts count,
// so a player cannot hammer the endpoint looking for a lucky guess.
const submitPerTeamBurst = 10

func (h *Handlers) submitFlag(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	var req struct {
		Flag string `json:"flag"`
	}
	if !decodeStrictJSON(w, r, &req) {
		return
	}
	ev, err := h.q.GetCurrentEvent(r.Context())
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusConflict, "closed", "当前没有进行中的赛事")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	team, err := h.q.GetTeamForUser(r.Context(), db.GetTeamForUserParams{EventID: ev.ID, UserID: su.UserID})
	if err != nil || team.Status != "approved" {
		writeError(w, http.StatusForbidden, "not_in_team", "当前账号不属于已批准队伍")
		return
	}
	if !h.submitLimiter.Allow(submitLimiterKey+strconv.FormatInt(team.ID, 10), rate.Every(6*time.Second), submitPerTeamBurst) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "提交过于频繁")
		return
	}
	if h.submissions == nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	res, err := h.submissions.Submit(r.Context(), ev, team.ID, req.Flag, h.clientIP(r))
	switch {
	case errors.Is(err, submission.ErrInvalidFormat):
		writeError(w, http.StatusBadRequest, "invalid_format", "Flag 格式不正确")
	case errors.Is(err, submission.ErrNotFound):
		writeError(w, http.StatusBadRequest, "not_found", "Flag 不存在")
	case errors.Is(err, submission.ErrSelf):
		writeError(w, http.StatusBadRequest, "self", "不能提交本队 Flag")
	case errors.Is(err, submission.ErrDuplicate):
		writeError(w, http.StatusConflict, "duplicate", "本回合已提交过该 Flag")
	case errors.Is(err, submission.ErrClosed):
		writeError(w, http.StatusConflict, "closed", "当前不在提交窗口")
	case err != nil:
		// The submitted flag never reaches the logs: only the event and team.
		h.log.Error("submit flag failed", "event_id", ev.ID, "team_id", team.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
	default:
		// Alerts are advisory: a failed evaluation never undoes the capture.
		if h.alerts != nil {
			if err := h.alerts.EvaluateSubmission(r.Context(), ev.ID, res.RoundID, res.RoundSeq, res.VictimGameboxID, h.clientIP(r)); err != nil {
				h.log.Warn("anti-cheat evaluate failed", "event_id", ev.ID, "error", err)
			}
		}
		h.publishSubmission(r.Context(), ev.ID, res.SubmissionID)
		h.publishLiveScoreboard(r.Context(), ev.ID)
		writeJSON(w, http.StatusCreated, res)
	}
}

// publishLiveScoreboard pushes an incremental scoreboard frame after an
// accepted submission. History is dropped: the reducer ignores it on event
// frames, and a round that flipped to settling between accept and publish has
// no running round to report, which would otherwise add a round_seq:0 point to
// the client's curve.
func (h *Handlers) publishLiveScoreboard(ctx context.Context, eventID int64) {
	if h.hub == nil {
		return
	}
	snapshot, err := h.scoreboardSnapshot(ctx, eventID)
	if err != nil || snapshot.RoundSeq == 0 {
		return
	}
	snapshot.History = nil
	h.hub.Publish(eventID, "scoreboard", snapshot)
}

// currentEvent is public: it exposes schedule and rules, but never screen_token.
func (h *Handlers) currentEvent(w http.ResponseWriter, r *http.Request) {
	ev, err := h.q.GetCurrentEvent(r.Context())
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "no_event", "当前没有进行中的赛事")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": ev.ID, "name": ev.Name, "description": ev.Description,
		"status": ev.Status, "round_duration_seconds": ev.RoundDurationSeconds,
		"rules": json.RawMessage(ev.Rules), "flag_format": ev.FlagFormat,
	})
}

type mySSH struct {
	Host     string `json:"host"`
	Port     int32  `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
}

type myGamebox struct {
	ID         int64  `json:"id"`
	TargetName string `json:"target_name"`
	HostPort   *int32 `json:"host_port,omitempty"`
	Status     string `json:"status"`
	Flag       string `json:"flag,omitempty"`
	SSH        *mySSH `json:"ssh,omitempty"`
}

func (h *Handlers) myGameboxes(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	ev, err := h.q.GetCurrentEvent(r.Context())
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSON(w, http.StatusOK, map[string]any{"gameboxes": []myGamebox{}})
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	team, err := h.q.GetTeamForUser(r.Context(), db.GetTeamForUserParams{EventID: ev.ID, UserID: su.UserID})
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"gameboxes": []myGamebox{}})
		return
	}
	rows, err := h.q.ListGameboxesWithFlagByTeam(r.Context(), db.ListGameboxesWithFlagByTeamParams{EventID: ev.ID, TeamID: team.ID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	rules, _ := event.ParseRules(ev.Rules)
	roundRow, roundErr := h.q.GetRunningRound(r.Context(), ev.ID)
	out := make([]myGamebox, 0, len(rows))
	for _, row := range rows {
		item := myGamebox{ID: row.ID, TargetName: row.TargetName, Status: row.Status}
		if row.HostPort.Valid {
			port := row.HostPort.Int32
			item.HostPort = &port
		}
		// Credentials are only meaningful once the container is running and
		// both the stored ciphertext and the published port exist.
		if h.gameboxes != nil && h.cfg.PublicHost != "" && row.Status == "running" && row.SshEnabled &&
			row.SshHostPort.Valid && len(row.SshPasswordCiphertext) > 0 {
			cred, err := h.gameboxes.SSHCredential(r.Context(), row.ID)
			switch {
			case err == nil:
				item.SSH = &mySSH{
					Host: h.cfg.PublicHost, Port: cred.Port,
					Username: cred.Username, Password: cred.Password,
				}
			case !errors.Is(err, gamebox.ErrSSHUnavailable):
				h.log.Warn("decrypt ssh credential failed", "gamebox_id", row.ID, "error", err)
			}
		}
		// Plaintext only for this team's own boxes in the current round, and
		// only when the event rules allow showing it.
		if rules.ShowOwnFlag && roundErr == nil && row.CurrentFlagRound.Valid && row.CurrentFlagRound.Int64 == int64(roundRow.Seq) && len(row.CurrentFlagCiphertext) > 0 && h.flags != nil {
			gen := h.flags.Generator(ev.FlagFormat)
			if plain, err := gen.Decrypt(row.CurrentFlagCiphertext); err == nil {
				item.Flag = plain
			}
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"gameboxes": out})
}

type playerSubmissionView struct {
	ID             int64     `json:"id"`
	RoundSeq       int32     `json:"round_seq"`
	TargetName     string    `json:"target_name"`
	VictimTeamName string    `json:"victim_team_name"`
	IsValid        bool      `json:"is_valid"`
	Reason         string    `json:"reason"`
	Points         int32     `json:"points"`
	CreatedAt      time.Time `json:"created_at"`
}

func (h *Handlers) mySubmissions(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	ev, err := h.q.GetCurrentEvent(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"submissions": []playerSubmissionView{}})
		return
	}
	team, err := h.q.GetTeamForUser(r.Context(), db.GetTeamForUserParams{EventID: ev.ID, UserID: su.UserID})
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"submissions": []playerSubmissionView{}})
		return
	}
	rows, err := h.q.ListSubmissionsForTeam(r.Context(), db.ListSubmissionsForTeamParams{EventID: ev.ID, SubmitterTeamID: team.ID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]playerSubmissionView, 0, len(rows))
	for _, row := range rows {
		out = append(out, playerSubmissionView{
			ID: row.ID, RoundSeq: row.RoundSeq, TargetName: row.TargetName,
			VictimTeamName: row.VictimTeamName, IsValid: row.IsValid,
			Reason: row.Reason, Points: row.Points, CreatedAt: row.CreatedAt.Time,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"submissions": out})
}

type playerEventView struct {
	ID                   int64           `json:"id"`
	Name                 string          `json:"name"`
	Description          string          `json:"description"`
	Status               string          `json:"status"`
	RegistrationMode     string          `json:"registration_mode"`
	StartAt              *time.Time      `json:"start_at"`
	EndAt                *time.Time      `json:"end_at"`
	RoundDurationSeconds int32           `json:"round_duration_seconds"`
	Rules                json.RawMessage `json:"rules"`
	FlagFormat           string          `json:"flag_format"`
}

func (h *Handlers) playerEvent(w http.ResponseWriter, r *http.Request) {
	ev, err := h.q.GetPlayerEvent(r.Context())
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "no_event", "当前没有可参与的赛事")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, playerEventView{
		ID: ev.ID, Name: ev.Name, Description: ev.Description, Status: ev.Status,
		RegistrationMode: ev.RegistrationMode,
		StartAt:          timePtr(ev.StartAt), EndAt: timePtr(ev.EndAt),
		RoundDurationSeconds: ev.RoundDurationSeconds,
		Rules:                json.RawMessage(ev.Rules), FlagFormat: ev.FlagFormat,
	})
}

func (h *Handlers) myTeam(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	ev, err := h.q.GetPlayerEvent(r.Context())
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSON(w, http.StatusOK, map[string]any{"team": nil})
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	tm, err := h.q.GetTeamForUser(r.Context(), db.GetTeamForUserParams{EventID: ev.ID, UserID: su.UserID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSON(w, http.StatusOK, map[string]any{"team": nil})
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	count, err := h.q.CountTeamMembers(r.Context(), tm.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"team": toTeamResponse(tm, count)})
}

type batchSubmissionResult struct {
	Accepted bool   `json:"accepted"`
	Points   int    `json:"points"`
	RoundSeq int32  `json:"round_seq"`
	Code     string `json:"code,omitempty"`
	Message  string `json:"message,omitempty"`
	// victimID and roundID stay internal: the anti-cheat rules need them, the
	// player-facing batch response does not.
	victimID int64 `json:"-"`
	roundID  int64 `json:"-"`
}

// submitFlags accepts 1-50 flags per request. One rate-limit token covers the
// whole request, so a legitimate batch is never rejected by the single-flag
// budget; a second per-flag bucket inside the loop keeps the sustained rate at
// ~10 flags/minute while still allowing one 50-flag burst.
func (h *Handlers) submitFlags(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	var req struct {
		Flags []string `json:"flags"`
	}
	if !decodeStrictJSON(w, r, &req) {
		return
	}
	if len(req.Flags) == 0 || len(req.Flags) > 50 {
		writeError(w, http.StatusBadRequest, "bad_flags", "一次需要提交 1–50 个 Flag")
		return
	}
	ev, err := h.q.GetCurrentEvent(r.Context())
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusConflict, "closed", "当前没有进行中的赛事")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	team, err := h.q.GetTeamForUser(r.Context(), db.GetTeamForUserParams{EventID: ev.ID, UserID: su.UserID})
	if err != nil || team.Status != "approved" {
		writeError(w, http.StatusForbidden, "not_in_team", "当前账号不属于已批准队伍")
		return
	}
	if !h.submitLimiter.Allow(submitLimiterKey+strconv.FormatInt(team.ID, 10), rate.Every(6*time.Second), submitPerTeamBurst) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "提交过于频繁")
		return
	}
	if h.submissions == nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}

	results := make([]batchSubmissionResult, 0, len(req.Flags))
	acceptedIDs := make([]int64, 0, len(req.Flags))
	for _, raw := range req.Flags {
		if !h.batchFlagLimiter.Allow("batch:"+strconv.FormatInt(team.ID, 10), rate.Every(6*time.Second), 50) {
			item := batchSubmissionResult{Code: "rate_limited", Message: "提交过于频繁"}
			results = append(results, item)
			continue
		}
		res, err := h.submissions.Submit(r.Context(), ev, team.ID, raw, h.clientIP(r))
		item := batchSubmissionResult{}
		cancelled := false
		switch {
		case errors.Is(err, submission.ErrInvalidFormat):
			item.Code, item.Message = "invalid_format", "Flag 格式不正确"
		case errors.Is(err, submission.ErrNotFound):
			item.Code, item.Message = "not_found", "Flag 不存在"
		case errors.Is(err, submission.ErrSelf):
			item.Code, item.Message = "self", "不能提交本队 Flag"
		case errors.Is(err, submission.ErrDuplicate):
			item.Code, item.Message = "duplicate", "本回合已提交过该 Flag"
		case errors.Is(err, submission.ErrClosed):
			item.Code, item.Message = "closed", "当前不在提交窗口"
		case err != nil:
			// The submitted flag never reaches the logs: only the event and team.
			h.log.Error("batch submit flag failed", "event_id", ev.ID, "team_id", team.ID, "error", err)
			item.Code, item.Message = "internal", "服务器错误"
			// A cancelled or timed-out request cannot submit the rest of the
			// batch; stop instead of recording one failure per remaining flag.
			cancelled = errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
		default:
			item.Accepted, item.Points, item.RoundSeq = true, res.Points, res.RoundSeq
			item.victimID = res.VictimGameboxID
			item.roundID = res.RoundID
			acceptedIDs = append(acceptedIDs, res.SubmissionID)
		}
		results = append(results, item)
		if cancelled {
			break
		}
	}
	// Alerts are advisory: a failed evaluation never undoes the captures.
	if h.alerts != nil {
		for _, item := range results {
			if !item.Accepted {
				continue
			}
			if err := h.alerts.EvaluateSubmission(r.Context(), ev.ID, item.roundID, item.RoundSeq, item.victimID, h.clientIP(r)); err != nil {
				h.log.Warn("anti-cheat evaluate failed", "event_id", ev.ID, "error", err)
			}
		}
	}
	for _, id := range acceptedIDs {
		h.publishSubmission(r.Context(), ev.ID, id)
	}
	if len(acceptedIDs) > 0 {
		h.publishLiveScoreboard(r.Context(), ev.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (h *Handlers) selfResetGamebox(w http.ResponseWriter, r *http.Request) {
	gameboxID, ok := gameboxIDParam(w, r)
	if !ok {
		return
	}
	su, _ := sessionFrom(r.Context())
	ev, err := h.q.GetCurrentEvent(r.Context())
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusConflict, "closed", "当前没有进行中的赛事")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	team, err := h.q.GetTeamForUser(r.Context(), db.GetTeamForUserParams{EventID: ev.ID, UserID: su.UserID})
	if err != nil || team.Status != "approved" {
		writeError(w, http.StatusForbidden, "not_in_team", "当前账号不属于已批准队伍")
		return
	}
	gb, err := h.q.GetGamebox(r.Context(), gameboxID)
	if err != nil || gb.TeamID != team.ID {
		// 不区分“不存在”和“不是你的”，避免探测别队实例。
		writeError(w, http.StatusNotFound, "gamebox_not_found", "实例不存在")
		return
	}
	rules, err := event.ParseRules(ev.Rules)
	if err != nil {
		rules = event.DefaultRules()
	}
	if rules.SelfReset != "cooldown" {
		writeError(w, http.StatusForbidden, "self_reset_disabled", "本赛事未开启自助重置")
		return
	}
	if !h.selfResetLimiter.Allow("self-reset:"+strconv.FormatInt(gameboxID, 10), rate.Every(60*time.Second), 1) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "重置过于频繁，请稍后再试")
		return
	}
	if h.gameboxes == nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	result, err := h.gameboxes.Reset(r.Context(), gameboxID, &su.UserID)
	switch {
	case errors.Is(err, gamebox.ErrBusy):
		writeError(w, http.StatusConflict, "gamebox_busy", "实例正在创建或重置，请稍后再试")
	case errors.Is(err, gamebox.ErrEventState):
		writeError(w, http.StatusConflict, "event_not_resettable", "当前赛事状态不能重置实例")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
	default:
		h.auditEvent(r, &su.UserID, ev.ID, "gamebox.reset_requested", map[string]any{
			"gamebox_id": gameboxID, "self": true,
			"port_changed": result.PortChanged, "host_port": result.HostPort,
		})
		writeJSON(w, http.StatusOK, result)
	}
}
