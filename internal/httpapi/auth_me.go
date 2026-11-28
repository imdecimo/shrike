package httpapi

import (
	"net/http"
)

func (h *Handlers) me(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"user": map[string]any{
			"id": su.UserID, "username": su.Username, "role": su.Role,
		},
		"csrf_token": su.CSRFToken,
	})
}
