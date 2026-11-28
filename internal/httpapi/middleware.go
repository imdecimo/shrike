package httpapi

import (
	"context"
	"crypto/subtle"
	"net/http"
	"net/url"
	"strings"

	"github.com/decimo/awd-arena/internal/auth"
)

func (h *Handlers) loadSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookieName)
		if err != nil || cookie.Value == "" {
			next.ServeHTTP(w, r)
			return
		}
		row, err := h.q.GetSession(r.Context(), auth.HashToken(cookie.Value))
		if err != nil {
			next.ServeHTTP(w, r)
			return
		}
		su := SessionUser{
			UserID: row.UserID, Username: row.Username, Role: row.GlobalRole,
			Disabled: row.Disabled, SessionID: row.ID, CSRFToken: row.CsrfToken,
		}
		_ = h.q.TouchSession(r.Context(), row.ID)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionKey, su)))
	})
}

func (h *Handlers) requireSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		su, ok := sessionFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "请先登录")
			return
		}
		if su.Disabled {
			writeError(w, http.StatusForbidden, "account_disabled", "账号已被禁用")
			return
		}
		next(w, r)
	}
}

func (h *Handlers) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return h.requireSession(func(w http.ResponseWriter, r *http.Request) {
		su, _ := sessionFrom(r.Context())
		if su.Role != "platform_admin" {
			writeError(w, http.StatusForbidden, "forbidden", "需要平台管理员权限")
			return
		}
		next(w, r)
	})
}

func (h *Handlers) csrfProtect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		su, ok := sessionFrom(r.Context())
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		got := r.Header.Get("X-CSRF-Token")
		if subtle.ConstantTimeCompare([]byte(got), []byte(su.CSRFToken)) != 1 {
			writeError(w, http.StatusForbidden, "csrf_failed", "请求校验失败，请刷新页面重试")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Handlers) checkOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		origin := r.Header.Get("Origin")
		if origin == "" {
			next.ServeHTTP(w, r)
			return
		}
		u, err := url.Parse(origin)
		allowed := err == nil && (u.Host == r.Host || strings.TrimRight(origin, "/") == h.cfg.PublicBaseURL)
		if !allowed {
			writeError(w, http.StatusForbidden, "bad_origin", "请求来源不被允许")
			return
		}
		next.ServeHTTP(w, r)
	})
}
