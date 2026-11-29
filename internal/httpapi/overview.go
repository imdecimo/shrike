package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/realtime"
	"github.com/decimo/shrike/internal/store/db"
)

type overviewGameboxes struct {
	Pending  int32 `json:"pending"`
	Creating int32 `json:"creating"`
	Running  int32 `json:"running"`
	Stopped  int32 `json:"stopped"`
	Error    int32 `json:"error"`
	Removed  int32 `json:"removed"`
	Total    int32 `json:"total"`
}

type overviewChecks struct {
	OK     int32 `json:"ok"`
	Mumble int32 `json:"mumble"`
	Down   int32 `json:"down"`
	Error  int32 `json:"error"`
	Total  int32 `json:"total"`
}

type overviewSubmissions struct {
	Total      int64 `json:"total"`
	LastMinute int64 `json:"last_minute"`
}

type overviewView struct {
	EventID     int64               `json:"event_id"`
	EventStatus string              `json:"event_status"`
	Round       *realtime.RoundInfo `json:"round"`
	Gameboxes   overviewGameboxes   `json:"gameboxes"`
	Checks      overviewChecks      `json:"checks"`
	Submissions overviewSubmissions `json:"submissions"`
}

func (h *Handlers) eventOverview(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	ev, err := h.q.GetEvent(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
		return
	}
	out := overviewView{EventID: ev.ID, EventStatus: ev.Status}

	row, err := h.q.GetLatestRound(r.Context(), id)
	if err == nil && (row.Status == "running" || row.Status == "settling") {
		out.Round = roundInfoFromRow(row)
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}

	boxes, err := h.q.CountGameboxesByStatus(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	for _, item := range boxes {
		switch item.Status {
		case "pending":
			out.Gameboxes.Pending = item.Count
		case "creating":
			out.Gameboxes.Creating = item.Count
		case "running":
			out.Gameboxes.Running = item.Count
		case "stopped":
			out.Gameboxes.Stopped = item.Count
		case "error":
			out.Gameboxes.Error = item.Count
		case "removed":
			out.Gameboxes.Removed = item.Count
		}
		out.Gameboxes.Total += item.Count
	}

	if out.Round != nil {
		checks, err := h.q.CountLatestChecksByStatusForRound(r.Context(), out.Round.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		for _, item := range checks {
			switch item.Status {
			case "ok":
				out.Checks.OK = item.Count
			case "mumble":
				out.Checks.Mumble = item.Count
			case "down":
				out.Checks.Down = item.Count
			case "error":
				out.Checks.Error = item.Count
			}
			out.Checks.Total += item.Count
		}
	}

	out.Submissions.Total, err = h.q.CountValidSubmissionsByEvent(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out.Submissions.LastMinute, err = h.q.CountSubmissionsSince(r.Context(), db.CountSubmissionsSinceParams{
		EventID: id, CreatedAt: pgtype.Timestamptz{Time: time.Now().Add(-time.Minute), Valid: true},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"overview": out})
}
