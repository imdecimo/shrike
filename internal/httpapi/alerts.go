package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/decimo/shrike/internal/store/db"
)

type alertView struct {
	ID        int64           `json:"id"`
	EventID   int64           `json:"event_id"`
	Rule      string          `json:"rule"`
	Severity  string          `json:"severity"`
	Subject   string          `json:"subject"`
	Detail    json.RawMessage `json:"detail"`
	CreatedAt time.Time       `json:"created_at"`
}

func (h *Handlers) listAlerts(w http.ResponseWriter, r *http.Request) {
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
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 200 {
			writeError(w, http.StatusBadRequest, "bad_limit", "limit 需在 1–200")
			return
		}
		limit = n
	}
	rows, err := h.q.ListAntiCheatAlerts(r.Context(), db.ListAntiCheatAlertsParams{EventID: id, Limit: int32(limit)})
	if err != nil {
		h.log.Error("list anti-cheat alerts failed", "event_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]alertView, 0, len(rows))
	for _, row := range rows {
		out = append(out, alertView{
			ID: row.ID, EventID: row.EventID, Rule: row.Rule, Severity: row.Severity,
			Subject: row.Subject, Detail: json.RawMessage(row.Detail), CreatedAt: row.CreatedAt.Time,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"alerts": out})
}
