package httpapi

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/round"
	"github.com/decimo/shrike/internal/store/db"
)

type scoreRow struct {
	Rank          int32     `json:"rank"`
	TeamID        int64     `json:"team_id"`
	TeamName      string    `json:"team_name"`
	AttackPoints  int32     `json:"attack_points"`
	DefensePoints int32     `json:"defense_points"`
	Adjustment    int32     `json:"adjustment_points"`
	RoundTotal    int32     `json:"round_total"`
	Cumulative    int32     `json:"cumulative_total"`
	LastScoreAt   time.Time `json:"last_score_at"`
}

type scoreHistoryRow struct {
	RoundID       int64     `json:"round_id"`
	RoundSeq      int32     `json:"round_seq"`
	Rank          int32     `json:"rank"`
	TeamID        int64     `json:"team_id"`
	TeamName      string    `json:"team_name"`
	AttackPoints  int32     `json:"attack_points"`
	DefensePoints int32     `json:"defense_points"`
	Adjustment    int32     `json:"adjustment_points"`
	RoundTotal    int32     `json:"round_total"`
	Cumulative    int32     `json:"cumulative_total"`
	LastScoreAt   time.Time `json:"last_score_at"`
}

// canViewScores lets anyone read a public scoreboard. Otherwise the caller must
// be platform staff, staff of this event, or a member of one of its teams.
func (h *Handlers) canViewScores(r *http.Request, ev db.Event) bool {
	if ev.PublicScoreboard {
		return true
	}
	su, ok := sessionFrom(r.Context())
	if !ok {
		return false
	}
	role := h.eventRole(r.Context(), ev.ID, su.UserID, su.Role)
	if role == eventRolePlatformRoot || role == eventRoleAdmin || role == eventRoleReferee {
		return true
	}
	_, err := h.q.GetTeamForUser(r.Context(), db.GetTeamForUserParams{EventID: ev.ID, UserID: su.UserID})
	return err == nil
}

func (h *Handlers) loadScoreEvent(w http.ResponseWriter, r *http.Request) (db.Event, bool) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return db.Event{}, false
	}
	ev, err := h.q.GetEvent(r.Context(), id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
			return db.Event{}, false
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return db.Event{}, false
	}
	if !h.canViewScores(r, ev) {
		writeError(w, http.StatusForbidden, "forbidden", "无权查看排行榜")
		return db.Event{}, false
	}
	return ev, true
}

func (h *Handlers) scoreboard(w http.ResponseWriter, r *http.Request) {
	ev, ok := h.loadScoreEvent(w, r)
	if !ok {
		return
	}
	rows, err := h.q.ListLatestSnapshots(r.Context(), ev.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]scoreRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, scoreRow{
			Rank: row.Rank, TeamID: row.TeamID, TeamName: row.TeamName,
			AttackPoints: row.AttackPoints, DefensePoints: row.DefensePoints,
			Adjustment: row.AdjustmentPoints, RoundTotal: row.RoundTotal,
			Cumulative: row.CumulativeTotal, LastScoreAt: row.LastScoreAt.Time,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Rank != out[j].Rank {
			return out[i].Rank < out[j].Rank
		}
		return out[i].TeamID < out[j].TeamID
	})
	writeJSON(w, http.StatusOK, map[string]any{"event_id": ev.ID, "scores": out})
}

func (h *Handlers) scoreHistory(w http.ResponseWriter, r *http.Request) {
	ev, ok := h.loadScoreEvent(w, r)
	if !ok {
		return
	}
	rows, err := h.q.ListSnapshotsByEvent(r.Context(), ev.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]scoreHistoryRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, scoreHistoryRow{
			RoundID: row.RoundID, RoundSeq: row.RoundSeq, Rank: row.Rank,
			TeamID: row.TeamID, TeamName: row.TeamName,
			AttackPoints: row.AttackPoints, DefensePoints: row.DefensePoints,
			Adjustment: row.AdjustmentPoints, RoundTotal: row.RoundTotal,
			Cumulative: row.CumulativeTotal, LastScoreAt: row.LastScoreAt.Time,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"event_id": ev.ID, "history": out})
}

type roundView struct {
	ID             int64      `json:"id"`
	EventID        int64      `json:"event_id"`
	Seq            int32      `json:"seq"`
	Status         string     `json:"status"`
	PlannedStartAt time.Time  `json:"planned_start_at"`
	StartedAt      *time.Time `json:"started_at"`
	EndedAt        *time.Time `json:"ended_at"`
	PausedAt       *time.Time `json:"paused_at"`
}

func timePtr(value pgtype.Timestamptz) *time.Time {
	if !value.Valid {
		return nil
	}
	t := value.Time
	return &t
}

func (h *Handlers) adminRounds(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	// Authorize before revealing whether the event exists.
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	if !h.requireEventExists(w, r, id) {
		return
	}
	rounds, err := h.q.ListRoundsByEvent(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]roundView, 0, len(rounds))
	for _, roundRow := range rounds {
		out = append(out, roundView{
			ID: roundRow.ID, EventID: roundRow.EventID, Seq: roundRow.Seq,
			Status: roundRow.Status, PlannedStartAt: roundRow.PlannedStartAt.Time,
			StartedAt: timePtr(roundRow.StartedAt), EndedAt: timePtr(roundRow.EndedAt),
			PausedAt: timePtr(roundRow.PausedAt),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"rounds": out})
}

func (h *Handlers) recomputeRound(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	if !h.requireEventExists(w, r, id) {
		return
	}
	seq, err := strconv.ParseInt(chi.URLParam(r, "seq"), 10, 32)
	if err != nil || seq <= 0 {
		writeError(w, http.StatusBadRequest, "bad_seq", "回合序号不合法")
		return
	}
	if h.rounds == nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	report, err := h.rounds.RecomputeFrom(r.Context(), id, seq)
	if errors.Is(err, round.ErrRecomputeState) {
		writeError(w, http.StatusConflict, "event_not_recomputable", "仅暂停或结束的赛事可重算")
		return
	}
	if errors.Is(err, round.ErrNothingToRecompute) {
		writeError(w, http.StatusConflict, "no_settled_rounds", "没有可重算的已结算回合")
		return
	}
	if err != nil {
		// Rounds before the failing one are already committed: record the
		// partial cascade so the audit log explains the half-updated board.
		if report.Rounds > 0 {
			su, _ := sessionFrom(r.Context())
			h.auditEvent(r, &su.UserID, id, "round.recomputed_partial", map[string]any{
				"from_seq": seq, "rounds": report.Rounds,
			})
		}
		h.log.Error("recompute failed", "event_id", id, "seq", seq, "rounds", report.Rounds, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, id, "round.recomputed", map[string]any{"from_seq": seq, "rounds": report.Rounds})
	writeJSON(w, http.StatusOK, report)
}

type scoreAdjustmentView struct {
	ID        int64     `json:"id"`
	EventID   int64     `json:"event_id"`
	TeamID    int64     `json:"team_id"`
	RoundID   int64     `json:"round_id"`
	Points    int32     `json:"points"`
	Reason    string    `json:"reason"`
	CreatedBy *int64    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
}

func (h *Handlers) roundAdjustments(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	seq, err := strconv.ParseInt(chi.URLParam(r, "seq"), 10, 32)
	if err != nil || seq <= 0 {
		writeError(w, http.StatusBadRequest, "bad_seq", "回合序号不合法")
		return
	}
	roundRow, err := h.q.GetRoundBySeq(r.Context(), db.GetRoundBySeqParams{EventID: id, Seq: int32(seq)})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "round_not_found", "回合不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	rows, err := h.q.ListAdjustmentsByRound(r.Context(), roundRow.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]scoreAdjustmentView, 0, len(rows))
	for _, row := range rows {
		view := scoreAdjustmentView{
			ID: row.ID, EventID: row.EventID, TeamID: row.TeamID, RoundID: row.RoundID,
			Points: row.Points, Reason: row.Reason, CreatedAt: row.CreatedAt.Time,
		}
		if row.CreatedBy.Valid {
			view.CreatedBy = &row.CreatedBy.Int64
		}
		out = append(out, view)
	}
	writeJSON(w, http.StatusOK, map[string]any{"adjustments": out})
}

func (h *Handlers) scoreAdjustment(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	var req struct {
		EventID int64  `json:"event_id"`
		TeamID  int64  `json:"team_id"`
		RoundID int64  `json:"round_id"`
		Points  int32  `json:"points"`
		Reason  string `json:"reason"`
	}
	if !decodeStrictJSON(w, r, &req) {
		return
	}
	if !h.requireEventRole(w, r, req.EventID, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	req.Reason = strings.TrimSpace(req.Reason)
	if req.Points == 0 || req.Reason == "" {
		writeError(w, http.StatusBadRequest, "invalid_adjustment", "分值与原因不能为空")
		return
	}
	ev, err := h.q.GetEvent(r.Context(), req.EventID)
	if err != nil {
		writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
		return
	}
	team, err := h.q.GetTeam(r.Context(), req.TeamID)
	if err != nil || team.EventID != ev.ID {
		writeError(w, http.StatusBadRequest, "bad_team", "队伍不属于该赛事")
		return
	}
	roundRow, err := h.q.GetRound(r.Context(), req.RoundID)
	if err != nil || roundRow.EventID != ev.ID {
		writeError(w, http.StatusBadRequest, "bad_round", "回合不属于该赛事")
		return
	}
	roundID := roundRow.ID
	if h.gameboxes == nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	// Serialise with settle: otherwise an adjustment can land between
	// computeRound reading adjustments and SetRoundSettled, and never reach the
	// snapshot. The round status is re-read under the lock for the same reason.
	unlock, err := h.gameboxes.AcquireEventLock(r.Context(), ev.ID)
	if err != nil {
		h.log.Error("lock event for adjustment failed", "event_id", ev.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer unlock()
	roundRow, err = h.q.GetRound(r.Context(), roundID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			h.log.Error("reload round for adjustment failed", "round_id", roundID, "error", err)
			writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		writeError(w, http.StatusBadRequest, "bad_round", "回合不属于该赛事")
		return
	}
	adj, err := h.q.CreateScoreAdjustment(r.Context(), db.CreateScoreAdjustmentParams{
		EventID: ev.ID, TeamID: team.ID, RoundID: roundID,
		Points: req.Points, Reason: req.Reason,
		CreatedBy: pgtype.Int8{Int64: su.UserID, Valid: true},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	recomputeRequired := roundRow.Status == "settled"
	h.auditEvent(r, &su.UserID, ev.ID, "score.adjusted", map[string]any{
		"team_id": team.ID, "round_id": roundID, "points": req.Points, "reason": req.Reason,
	})
	view := scoreAdjustmentView{
		ID: adj.ID, EventID: adj.EventID, TeamID: adj.TeamID, RoundID: adj.RoundID,
		Points: adj.Points, Reason: adj.Reason, CreatedAt: adj.CreatedAt.Time,
	}
	if adj.CreatedBy.Valid {
		view.CreatedBy = &adj.CreatedBy.Int64
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"adjustment": view, "recompute_required": recomputeRequired,
	})
}
