package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/decimo/awd-arena/internal/auth"
	"github.com/decimo/awd-arena/internal/store/db"
)

type credentialsRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (h *Handlers) publicSignupAllowed(ctx context.Context) bool {
	raw, err := h.q.GetSetting(ctx, "allow_public_signup")
	if err != nil {
		return true
	}
	var enabled bool
	if err := json.Unmarshal(raw, &enabled); err != nil {
		return true
	}
	return enabled
}

func (h *Handlers) register(w http.ResponseWriter, r *http.Request) {
	if !h.publicSignupAllowed(r.Context()) {
		writeError(w, http.StatusForbidden, "registration_closed", "平台已关闭自助注册")
		return
	}
	var req credentialsRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if msg := validateUsername(req.Username); msg != "" {
		writeError(w, http.StatusBadRequest, "invalid_username", msg)
		return
	}
	if msg := validatePassword(req.Password); msg != "" {
		writeError(w, http.StatusBadRequest, "invalid_password", msg)
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	user, err := h.q.CreateUser(r.Context(), db.CreateUserParams{
		Username: req.Username, PasswordHash: hash, GlobalRole: "user",
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			writeError(w, http.StatusConflict, "username_taken", "用户名已被占用")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	h.audit(r, &user.ID, "auth.register", "user", "", map[string]string{"username": user.Username})
	writeJSON(w, http.StatusCreated, map[string]any{
		"user": map[string]any{"id": user.ID, "username": user.Username, "role": user.GlobalRole},
	})
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (h *Handlers) changePassword(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	var req changePasswordRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	if msg := validatePassword(req.NewPassword); msg != "" {
		writeError(w, http.StatusBadRequest, "invalid_password", msg)
		return
	}
	user, err := h.q.GetUserByID(r.Context(), su.UserID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "账号不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	ok, err := auth.VerifyPassword(user.PasswordHash, req.CurrentPassword)
	if err != nil || !ok {
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "当前密码错误")
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := h.q.UpdatePassword(r.Context(), db.UpdatePasswordParams{ID: user.ID, PasswordHash: hash}); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	_ = h.q.DeleteOtherSessions(r.Context(), db.DeleteOtherSessionsParams{UserID: user.ID, ID: su.SessionID})
	h.audit(r, &user.ID, "auth.password.changed", "user", "", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
