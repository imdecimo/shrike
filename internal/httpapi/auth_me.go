package httpapi

import (
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
)

func (h *Handlers) me(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	user, err := h.q.GetUserByID(r.Context(), su.UserID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "账号不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user": map[string]any{
			"id": su.UserID, "username": su.Username, "role": su.Role,
			"avatar_url": avatarURL(user.AvatarPath),
		},
		"csrf_token": su.CSRFToken,
	})
}
