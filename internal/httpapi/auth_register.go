package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/time/rate"

	"github.com/decimo/shrike/internal/auth"
	"github.com/decimo/shrike/internal/store/db"
)

const (
	registerAttemptsPerMinute = 10
	passwordAttemptsPerMinute = 10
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
	// 指向指针：JSON null 会解析成功但保持 nil，按“未配置”处理，与缺失行一致。
	var enabled *bool
	if err := json.Unmarshal(raw, &enabled); err != nil || enabled == nil {
		return true
	}
	return *enabled
}

func (h *Handlers) register(w http.ResponseWriter, r *http.Request) {
	// 注册是未认证入口，每次成功路径都要付一次 argon2 的代价，先按 IP 限流。
	if !h.loginLimiter.Allow("register:ip:"+h.clientIP(r), rate.Limit(registerAttemptsPerMinute/60.0), registerAttemptsPerMinute) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "尝试过于频繁，请稍后再试")
		return
	}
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
		"user": map[string]any{"id": user.ID, "username": user.Username, "role": user.GlobalRole, "avatar_url": avatarURL(user.AvatarPath)},
	})
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (h *Handlers) changePassword(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	// 每请求一次校验 + 一次哈希，按用户限流，避免被盗会话无限猜测当前密码。
	if !h.loginLimiter.Allow("password:user:"+strconv.FormatInt(su.UserID, 10), rate.Limit(passwordAttemptsPerMinute/60.0), passwordAttemptsPerMinute) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "尝试过于频繁，请稍后再试")
		return
	}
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
	if err := h.q.DeleteOtherSessions(r.Context(), db.DeleteOtherSessionsParams{UserID: user.ID, ID: su.SessionID}); err != nil {
		// 密码已改成功，不能因为注销旧会话失败而让客户端重试（旧密码此时已失效）；
		// 但必须留下可观测记录，否则其它设备会静默保留旧凭据的登录态。
		h.log.Error("delete other sessions after password change failed", "error", err, "user_id", user.ID)
	}
	h.audit(r, &user.ID, "auth.password.changed", "user", "", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
