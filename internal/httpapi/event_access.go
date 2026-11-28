package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/decimo/shrike/internal/store/db"
)

type eventRole string

const (
	eventRoleNone         eventRole = ""
	eventRoleAdmin        eventRole = "admin"
	eventRoleReferee      eventRole = "referee"
	eventRolePlatformRoot eventRole = "platform_admin"
)

// eventRole resolves the caller's role for one event. Global platform admins
// outrank event staff; everything else comes from event_staff.
func (h *Handlers) eventRole(ctx context.Context, eventID, userID int64, globalRole string) eventRole {
	if globalRole == "platform_admin" {
		return eventRolePlatformRoot
	}
	role, err := h.q.GetEventStaffRole(ctx, db.GetEventStaffRoleParams{EventID: eventID, UserID: userID})
	if err != nil {
		// ErrNoRows is the normal "not on staff" case. A real query failure is
		// also treated as no access so it can never widen permissions.
		if !errors.Is(err, pgx.ErrNoRows) {
			h.log.Warn("event staff role lookup failed", "event_id", eventID, "user_id", userID, "error", err)
		}
		return eventRoleNone
	}
	return eventRole(role)
}

func (h *Handlers) requireEventRole(w http.ResponseWriter, r *http.Request, eventID int64, allowed ...eventRole) bool {
	su, _ := sessionFrom(r.Context())
	role := h.eventRole(r.Context(), eventID, su.UserID, su.Role)
	for _, a := range allowed {
		if role == a {
			return true
		}
	}
	writeError(w, http.StatusForbidden, "forbidden", "无权访问该赛事")
	return false
}
