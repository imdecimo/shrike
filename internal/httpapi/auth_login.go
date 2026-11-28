package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/time/rate"

	"github.com/decimo/awd-arena/internal/auth"
	"github.com/decimo/awd-arena/internal/store/db"
)

const (
	loginAttemptsPerMinute   = 10
	loginIPAttemptsPerMinute = 30
	loginBodyLimit           = 64 << 10
	maxUsernameLength        = 64
)

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (h *Handlers) setSessionCookie(w http.ResponseWriter, raw string, expires time.Time) {
	maxAge := int(time.Until(expires).Seconds())
	if maxAge < 0 {
		maxAge = 0
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookieName, Value: raw, Path: "/",
		HttpOnly: true, Secure: h.cfg.CookieSecure, SameSite: http.SameSiteLaxMode,
		Expires: expires, MaxAge: maxAge,
	})
}

func (h *Handlers) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookieName, Value: "", Path: "/",
		HttpOnly: true, Secure: h.cfg.CookieSecure, SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
}

func (h *Handlers) login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	r.Body = http.MaxBytesReader(w, r.Body, loginBodyLimit)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	// 用户名先校验，再拿去做限流键和审计值：空值或超长输入直接按凭据错误拒绝。
	// 否则随机超长用户名既能绕过 per-key 限流，又会让限流表和 audit_logs.detail 膨胀。
	if req.Username == "" || len(req.Username) > maxUsernameLength {
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "用户名或密码错误")
		return
	}

	ip := clientIP(r)
	// 第二维度按 IP 限流：单个来源即使不停更换用户名，能触发的 argon2 校验次数也有上限。
	if !h.loginLimiter.Allow("login:ip:"+ip, rate.Limit(loginIPAttemptsPerMinute/60.0), loginIPAttemptsPerMinute) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "尝试过于频繁，请稍后再试")
		return
	}
	// 限流键把用户名小写化：users.username 是 citext，大小写变体属于同一个账号。
	key := "login:" + ip + ":" + strings.ToLower(req.Username)
	if !h.loginLimiter.Allow(key, rate.Limit(loginAttemptsPerMinute/60.0), loginAttemptsPerMinute) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "尝试过于频繁，请稍后再试")
		return
	}

	user, err := h.q.GetUserByUsername(r.Context(), req.Username)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// 未知用户也做一次同等代价的校验，避免用响应时间枚举账号。
			_, _ = auth.VerifyPassword(h.dummyHash, req.Password)
			h.audit(r, nil, "auth.login.failed", "user", "", map[string]string{"username": req.Username, "reason": "unknown_user"})
			writeError(w, http.StatusUnauthorized, "invalid_credentials", "用户名或密码错误")
			return
		}
		h.log.Error("get user by username", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if user.Disabled {
		_, _ = auth.VerifyPassword(h.dummyHash, req.Password)
		h.audit(r, &user.ID, "auth.login.failed", "user", "", map[string]string{"reason": "disabled"})
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "用户名或密码错误")
		return
	}
	if user.LockedUntil.Valid && user.LockedUntil.Time.After(time.Now()) {
		h.audit(r, &user.ID, "auth.login.failed", "user", "", map[string]string{"reason": "locked"})
		writeError(w, http.StatusTooManyRequests, "locked", "账号暂时锁定，请稍后再试")
		return
	}

	ok, err := auth.VerifyPassword(user.PasswordHash, req.Password)
	if err != nil || !ok {
		if _, err := h.q.UpdateLoginFailure(r.Context(), user.ID); err != nil {
			h.log.Error("update login failure", "error", err, "user_id", user.ID)
		}
		h.audit(r, &user.ID, "auth.login.failed", "user", "", map[string]string{"reason": "bad_password"})
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "用户名或密码错误")
		return
	}

	s, err := auth.NewSession()
	if err != nil {
		h.log.Error("create session token", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	expires := time.Now().Add(auth.SessionTTL)
	if err := h.q.CreateSession(r.Context(), db.CreateSessionParams{
		ID: s.TokenHash, UserID: user.ID, CsrfToken: s.CSRFToken,
		Ip: clientIP(r), UserAgent: r.UserAgent(), ExpiresAt: pgtype.Timestamptz{Time: expires, Valid: true},
	}); err != nil {
		h.log.Error("create session", "error", err, "user_id", user.ID)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := h.q.UpdateLoginSuccess(r.Context(), user.ID); err != nil {
		h.log.Error("update login success", "error", err, "user_id", user.ID)
	}
	h.setSessionCookie(w, s.RawToken, expires)
	h.audit(r, &user.ID, "auth.login.success", "user", "", nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"user":       map[string]any{"id": user.ID, "username": user.Username, "role": user.GlobalRole},
		"csrf_token": s.CSRFToken,
	})
}

func (h *Handlers) logout(w http.ResponseWriter, r *http.Request) {
	if su, ok := sessionFrom(r.Context()); ok {
		if err := h.q.DeleteSession(r.Context(), su.SessionID); err != nil {
			h.log.Error("delete session", "error", err, "user_id", su.UserID)
		}
		h.audit(r, &su.UserID, "auth.logout", "user", "", nil)
	}
	h.clearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
