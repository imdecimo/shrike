package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/decimo/shrike/internal/store/db"
)

type eventStaffResponse struct {
	UserID   int64  `json:"user_id"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

func isEventStaffRole(role string) bool {
	return role == string(eventRoleAdmin) || role == string(eventRoleReferee)
}

// requireEventExists writes the 404/500 itself and reports whether the event
// can be used. Event-scoped write endpoints call it before looking at the body
// so a missing event is always reported as event_not_found.
func (h *Handlers) requireEventExists(w http.ResponseWriter, r *http.Request, id int64) bool {
	if _, err := h.q.GetEvent(r.Context(), id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
			return false
		}
		h.log.Error("get event failed", "event_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return false
	}
	return true
}

func (h *Handlers) listEventStaff(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	// Authorize before revealing whether the event exists: staff of a real event
	// pass, everyone else gets 403 even when the id is bogus.
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	if !h.requireEventExists(w, r, id) {
		return
	}
	rows, err := h.q.ListEventStaff(r.Context(), id)
	if err != nil {
		h.log.Error("list event staff failed", "event_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]eventStaffResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, eventStaffResponse{UserID: row.UserID, Username: row.Username, Role: row.Role})
	}
	writeJSON(w, http.StatusOK, map[string]any{"staff": out})
}

type eventStaffRequest struct {
	Username string `json:"username"`
	Role     string `json:"role"`
}

func (h *Handlers) addEventStaff(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventExists(w, r, id) {
		return
	}
	var req eventStaffRequest
	if !decodeStrictJSON(w, r, &req) {
		return
	}
	if !isEventStaffRole(req.Role) {
		writeError(w, http.StatusBadRequest, "invalid_role", "角色不合法")
		return
	}
	username := strings.TrimSpace(req.Username)
	if username == "" {
		writeError(w, http.StatusBadRequest, "invalid_username", "用户名不能为空")
		return
	}
	user, err := h.q.GetUserByUsername(r.Context(), username)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "user_not_found", "用户不存在")
			return
		}
		h.log.Error("get user by username failed", "username", username, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	previousRole, err := h.q.GetEventStaffRole(r.Context(), db.GetEventStaffRoleParams{EventID: id, UserID: user.ID})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			h.log.Error("get event staff role failed", "event_id", id, "user_id", user.ID, "error", err)
			writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		previousRole = ""
	}
	if err := h.q.UpsertEventStaff(r.Context(), db.UpsertEventStaffParams{
		EventID: id, UserID: user.ID, Role: req.Role,
	}); err != nil {
		h.log.Error("upsert event staff failed", "event_id", id, "user_id", user.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, id, "event.staff_added", map[string]any{
		"user_id": user.ID, "username": user.Username, "role": req.Role, "previous_role": previousRole,
	})
	status := http.StatusCreated
	if previousRole != "" {
		status = http.StatusOK
	}
	writeJSON(w, status, eventStaffResponse{UserID: user.ID, Username: user.Username, Role: req.Role})
}

func (h *Handlers) removeEventStaff(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventExists(w, r, id) {
		return
	}
	userID, err := strconv.ParseInt(chi.URLParam(r, "userID"), 10, 64)
	if err != nil || userID <= 0 {
		writeError(w, http.StatusBadRequest, "bad_user_id", "用户 ID 不合法")
		return
	}
	role, err := h.q.GetEventStaffRole(r.Context(), db.GetEventStaffRoleParams{EventID: id, UserID: userID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "staff_not_found", "该用户不是赛事 staff")
			return
		}
		h.log.Error("get event staff role failed", "event_id", id, "user_id", userID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := h.q.DeleteEventStaff(r.Context(), db.DeleteEventStaffParams{EventID: id, UserID: userID}); err != nil {
		h.log.Error("delete event staff failed", "event_id", id, "user_id", userID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, id, "event.staff_removed", map[string]any{"user_id": userID, "role": role})
	w.WriteHeader(http.StatusNoContent)
}
