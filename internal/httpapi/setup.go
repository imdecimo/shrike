package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/time/rate"

	"github.com/decimo/awd-arena/internal/auth"
	"github.com/decimo/awd-arena/internal/store"
)

const setupAttemptsPerMinute = 10

func (h *Handlers) setupStatus(w http.ResponseWriter, r *http.Request) {
	n, err := h.q.CountPlatformAdmins(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"needs_setup": n == 0})
}

type setupRequest struct {
	Token    string `json:"token"`
	Username string `json:"username"`
	Password string `json:"password"`
}

func (h *Handlers) setup(w http.ResponseWriter, r *http.Request) {
	var req setupRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	// 初始化是接管平台的入口，必须先按 IP 限流再比对令牌，否则令牌可被无限次猜。
	if !h.loginLimiter.Allow("setup:ip:"+h.clientIP(r), rate.Limit(setupAttemptsPerMinute/60.0), setupAttemptsPerMinute) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "尝试过于频繁，请稍后再试")
		return
	}
	n, err := h.q.CountPlatformAdmins(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if n > 0 {
		writeError(w, http.StatusConflict, "setup_complete", "平台已完成初始化")
		return
	}
	if h.cfg.AdminBootstrapToken == "" || subtle.ConstantTimeCompare([]byte(req.Token), []byte(h.cfg.AdminBootstrapToken)) != 1 {
		// 审计只记来源与失败原因，绝不写入请求里的令牌值。
		h.audit(r, nil, "platform.setup.failed", "", "", map[string]string{"reason": "invalid_token"})
		writeError(w, http.StatusForbidden, "invalid_token", "初始化令牌错误")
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
	user, err := store.CreateFirstAdmin(r.Context(), h.pool, req.Username, hash)
	if err != nil {
		if errors.Is(err, store.ErrSetupComplete) {
			writeError(w, http.StatusConflict, "setup_complete", "平台已完成初始化")
			return
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			writeError(w, http.StatusConflict, "username_taken", "用户名已被占用")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	h.audit(r, &user.ID, "platform.setup", "user", "", map[string]string{"username": user.Username})
	writeJSON(w, http.StatusCreated, map[string]any{
		"user": map[string]any{"id": user.ID, "username": user.Username, "role": user.GlobalRole},
	})
}
