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
	res, err := h.submissions.Submit(r.Context(), ev, team.ID, req.Flag)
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

type myGamebox struct {
	ID         int64  `json:"id"`
	TargetName string `json:"target_name"`
	HostPort   *int32 `json:"host_port,omitempty"`
	Status     string `json:"status"`
	Flag       string `json:"flag,omitempty"`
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

func (h *Handlers) mySubmissions(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	ev, err := h.q.GetCurrentEvent(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"submissions": []db.ListSubmissionsForTeamRow{}})
		return
	}
	team, err := h.q.GetTeamForUser(r.Context(), db.GetTeamForUserParams{EventID: ev.ID, UserID: su.UserID})
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"submissions": []db.ListSubmissionsForTeamRow{}})
		return
	}
	rows, err := h.q.ListSubmissionsForTeam(r.Context(), db.ListSubmissionsForTeamParams{EventID: ev.ID, SubmitterTeamID: team.ID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if rows == nil {
		rows = []db.ListSubmissionsForTeamRow{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"submissions": rows})
}
