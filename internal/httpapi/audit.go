package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
)

type auditEntryView struct {
	ID            int64           `json:"id"`
	ActorUserID   *int64          `json:"actor_user_id"`
	ActorUsername string          `json:"actor_username"`
	EventID       *int64          `json:"event_id"`
	Action        string          `json:"action"`
	TargetType    string          `json:"target_type"`
	TargetID      string          `json:"target_id"`
	Detail        json.RawMessage `json:"detail"`
	IP            string          `json:"ip"`
	CreatedAt     time.Time       `json:"created_at"`
}

func actorID(v pgtype.Int8) *int64 {
	if !v.Valid {
		return nil
	}
	id := v.Int64
	return &id
}

func eventIDPtr(v pgtype.Int8) *int64 {
	if !v.Valid {
		return nil
	}
	id := v.Int64
	return &id
}

func (h *Handlers) auditLog(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 200 {
			writeError(w, http.StatusBadRequest, "bad_limit", "limit 需在 1–200")
			return
		}
		limit = parsed
	}
	beforeID, _ := strconv.ParseInt(r.URL.Query().Get("before_id"), 10, 64)
	action := r.URL.Query().Get("action")

	rawEvent := r.URL.Query().Get("event_id")
	if rawEvent == "" {
		su, _ := sessionFrom(r.Context())
		if su.Role != "platform_admin" {
			writeError(w, http.StatusForbidden, "forbidden", "只有平台管理员可以查看全局审计")
			return
		}
		rows, err := h.q.ListAuditLogs(r.Context(), db.ListAuditLogsParams{
			Action: action, BeforeID: beforeID, RowLimit: int32(limit),
		})
		if err != nil {
			h.log.Error("list audit logs failed", "error", err)
			writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		out := make([]auditEntryView, 0, len(rows))
		for _, row := range rows {
			out = append(out, auditEntryView{
				ID: row.ID, ActorUserID: actorID(row.ActorUserID), ActorUsername: row.ActorUsername,
				EventID: eventIDPtr(row.EventID), Action: row.Action,
				TargetType: row.TargetType, TargetID: row.TargetID,
				Detail: json.RawMessage(row.Detail), IP: row.Ip, CreatedAt: row.CreatedAt.Time,
			})
		}
		writeAuditPage(w, out, limit)
		return
	}

	eventID, err := strconv.ParseInt(rawEvent, 10, 64)
	if err != nil || eventID <= 0 {
		writeError(w, http.StatusBadRequest, "bad_event_id", "赛事 ID 不合法")
		return
	}
	if !h.requireEventRole(w, r, eventID, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	if !h.requireEventExists(w, r, eventID) {
		return
	}
	rows, err := h.q.ListEventAuditLogs(r.Context(), db.ListEventAuditLogsParams{
		EventID: eventID, Action: action, BeforeID: beforeID, RowLimit: int32(limit),
	})
	if err != nil {
		h.log.Error("list audit logs failed", "event_id", eventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]auditEntryView, 0, len(rows))
	for _, row := range rows {
		out = append(out, auditEntryView{
			ID: row.ID, ActorUserID: actorID(row.ActorUserID), ActorUsername: row.ActorUsername,
			EventID: eventIDPtr(row.EventID), Action: row.Action,
			TargetType: row.TargetType, TargetID: row.TargetID,
			Detail: json.RawMessage(row.Detail), IP: row.Ip, CreatedAt: row.CreatedAt.Time,
		})
	}
	writeAuditPage(w, out, limit)
}

func writeAuditPage(w http.ResponseWriter, entries []auditEntryView, limit int) {
	var next *int64
	if len(entries) == limit && len(entries) > 0 {
		id := entries[len(entries)-1].ID
		next = &id
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries, "next_before_id": next})
}
