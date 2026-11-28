package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/time/rate"

	"github.com/decimo/awd-arena/internal/auth"
	"github.com/decimo/awd-arena/internal/config"
	"github.com/decimo/awd-arena/internal/store/db"
	"github.com/decimo/awd-arena/internal/store/storetest"
)

func newAuthTestServer(t *testing.T) (http.Handler, *pgxpool.Pool, *db.Queries, string, string) {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	hash, err := auth.HashPassword("correct-password")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if _, err := q.CreateUser(context.Background(), db.CreateUserParams{
		Username: "alice", PasswordHash: hash, GlobalRole: "user",
	}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	h := New(Deps{Cfg: config.Config{AppEnv: "development", PublicBaseURL: "http://localhost:5173"}, Pool: pool, Queries: q})
	return h, pool, q, "alice", "correct-password"
}

func postJSON(t *testing.T, h http.Handler, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func postLoginFrom(t *testing.T, h http.Handler, remoteAddr string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = remoteAddr
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func postLoginDirect(t *testing.T, h *Handlers, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.login(rec, req)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}
	return body.Error.Code
}

func TestLoginSuccessSetsCookie(t *testing.T) {
	h, pool, _, username, password := newAuthTestServer(t)
	rec := postJSON(t, h, "/api/auth/login", map[string]string{"username": username, "password": password})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != sessionCookieName || !cookies[0].HttpOnly {
		t.Fatalf("unexpected cookies: %+v", cookies)
	}
	var count int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE action='auth.login.success'`).Scan(&count); err != nil {
		t.Fatalf("audit query: %v", err)
	}
	if count != 1 {
		t.Fatalf("audit count = %d", count)
	}
}

func TestLogoutInvalidatesSession(t *testing.T) {
	h, _, _, username, password := newAuthTestServer(t)
	loginRec := postJSON(t, h, "/api/auth/login", map[string]string{"username": username, "password": password})
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login status = %d body = %s", loginRec.Code, loginRec.Body.String())
	}
	var body struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(loginRec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode login: %v", err)
	}
	cookie := loginRec.Result().Cookies()[0]

	req := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", body.CSRFToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("logout status = %d body = %s", rec.Code, rec.Body.String())
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	req2.AddCookie(cookie)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("me after logout status = %d, want 401", rec2.Code)
	}
}

func TestLoginWrongPasswordAndLockout(t *testing.T) {
	h, _, _, username, _ := newAuthTestServer(t)
	for i := 0; i < 10; i++ {
		rec := postJSON(t, h, "/api/auth/login", map[string]string{"username": username, "password": "wrong"})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, rec.Code)
		}
	}
	rec := postJSON(t, h, "/api/auth/login", map[string]string{"username": username, "password": "correct-password"})
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("locked status = %d, want 429", rec.Code)
	}
}

func TestLoginIgnoresSpoofedForwardedForByDefault(t *testing.T) {
	h, _, _, _, _ := newAuthTestServer(t)
	// 使用不存在的用户，避免触发账号锁定，只观察 IP 限流。
	for i := 0; i < 10; i++ {
		raw, _ := json.Marshal(map[string]string{"username": "ghost", "password": "wrong"})
		req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", "10.0.0."+strconv.Itoa(i+1))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, rec.Code)
		}
	}
	raw, _ := json.Marshal(map[string]string{"username": "ghost", "password": "wrong"})
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", "192.168.1.1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429 (spoofed XFF must not reset the limit)", rec.Code)
	}
}

func TestLoginLocksAccountAfterTenFailures(t *testing.T) {
	h, pool, q, username, password := newAuthTestServer(t)
	ctx := context.Background()
	// 每次换一个来源 IP，绕过按 IP 的登录限流，单独观察账号锁定。
	for i := 0; i < 10; i++ {
		rec := postLoginFrom(t, h, "198.51.100."+strconv.Itoa(i+1)+":4000",
			map[string]string{"username": username, "password": "wrong"})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d body = %s, want 401", i+1, rec.Code, rec.Body.String())
		}
	}
	u, err := q.GetUserByUsername(ctx, username)
	if err != nil {
		t.Fatalf("GetUserByUsername: %v", err)
	}
	if u.FailedLoginCount != 10 {
		t.Fatalf("failed_login_count = %d, want 10", u.FailedLoginCount)
	}
	if !u.LockedUntil.Valid {
		t.Fatalf("locked_until is NULL after 10 failures")
	}
	if d := time.Until(u.LockedUntil.Time); d < 14*time.Minute || d > 15*time.Minute {
		t.Fatalf("lock duration = %v, want about 15 minutes", d)
	}

	locked := postLoginFrom(t, h, "203.0.113.50:4000", map[string]string{"username": username, "password": password})
	if locked.Code != http.StatusTooManyRequests {
		t.Fatalf("locked login status = %d body = %s, want 429", locked.Code, locked.Body.String())
	}
	if code := errorCode(t, locked); code != "locked" {
		t.Fatalf("error code = %q, want locked (rate limit must not mask lockout)", code)
	}

	// 锁定到期后应恢复登录并清零失败计数。
	if _, err := pool.Exec(ctx, `UPDATE users SET locked_until = now() - interval '1 second' WHERE id = $1`, u.ID); err != nil {
		t.Fatalf("expire lock: %v", err)
	}
	recovered := postLoginFrom(t, h, "203.0.113.51:4000", map[string]string{"username": username, "password": password})
	if recovered.Code != http.StatusOK {
		t.Fatalf("login after lock expiry status = %d body = %s, want 200", recovered.Code, recovered.Body.String())
	}
	u, err = q.GetUserByUsername(ctx, username)
	if err != nil {
		t.Fatalf("GetUserByUsername: %v", err)
	}
	if u.FailedLoginCount != 0 || u.LockedUntil.Valid {
		t.Fatalf("after success failed_login_count = %d, locked_until valid = %v; want 0/false", u.FailedLoginCount, u.LockedUntil.Valid)
	}
}

func TestLoginTrustsForwardedForWhenProxyTrusted(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{
		Cfg:  config.Config{AppEnv: "development", PublicBaseURL: "http://localhost:5173", TrustProxy: true},
		Pool: pool, Queries: q,
	})
	attempt := func(xff string) int {
		raw, _ := json.Marshal(map[string]string{"username": "ghost", "password": "wrong"})
		req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", xff)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	for i := 0; i < 10; i++ {
		if code := attempt("10.9.0." + strconv.Itoa(i+1)); code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, code)
		}
	}
	// 换一个新 XFF 仍然放行：限流键来自可信的 XFF，而不是同一个 socket 地址。
	if code := attempt("10.9.0.99"); code != http.StatusUnauthorized {
		t.Fatalf("new trusted XFF status = %d, want 401 (limit must key on the trusted XFF)", code)
	}
	// 同一个 XFF 连续 10 次之后，第 11 次必须被限流。
	for i := 0; i < 10; i++ {
		if code := attempt("10.9.1.5"); code != http.StatusUnauthorized {
			t.Fatalf("same XFF attempt %d status = %d, want 401", i+1, code)
		}
	}
	if code := attempt("10.9.1.5"); code != http.StatusTooManyRequests {
		t.Fatalf("11th attempt from one XFF status = %d, want 429", code)
	}
}

func TestLoginRateLimitDefaults(t *testing.T) {
	h := newHandlers(Deps{Cfg: config.Config{AppEnv: "development"}})
	if h.loginPerIPBurst != loginIPAttemptsPerMinute || h.loginPerIPRate != rate.Limit(loginIPAttemptsPerMinute/60.0) {
		t.Fatalf("per-IP limit = %v/%d, want %v/%d",
			h.loginPerIPRate, h.loginPerIPBurst,
			rate.Limit(loginIPAttemptsPerMinute/60.0), loginIPAttemptsPerMinute)
	}
	if h.loginPerKeyBurst != loginAttemptsPerMinute || h.loginPerKeyRate != rate.Limit(loginAttemptsPerMinute/60.0) {
		t.Fatalf("per-key limit = %v/%d, want %v/%d",
			h.loginPerKeyRate, h.loginPerKeyBurst,
			rate.Limit(loginAttemptsPerMinute/60.0), loginAttemptsPerMinute)
	}
}

func TestLoginPerIPLimitsDistinctUsernames(t *testing.T) {
	pool := storetest.NewDB(t)
	h := newHandlers(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: db.New(pool)})
	// 把每 IP 令牌桶钉成确定值：burst 2 且不补充令牌，
	// 第 3 个不同用户名必然 429，不依赖 argon2 校验耗时是否已经补出令牌。
	h.loginPerIPBurst = 2
	h.loginPerIPRate = 0
	for i := 0; i < 2; i++ {
		rec := postLoginDirect(t, h, map[string]string{"username": "ghost" + strconv.Itoa(i), "password": "wrong"})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d body = %s, want 401", i+1, rec.Code, rec.Body.String())
		}
	}
	rec := postLoginDirect(t, h, map[string]string{"username": "ghost-final", "password": "wrong"})
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("3rd distinct-username attempt status = %d body = %s, want 429", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec); code != "rate_limited" {
		t.Fatalf("error code = %q, want rate_limited", code)
	}
}

func TestLoginRejectsOverlongAndEmptyUsername(t *testing.T) {
	// Queries 为 nil：用户名校验必须发生在任何数据库查询和 argon2 校验之前，
	// 否则这里会 panic，限流表也会留下攻击者构造的超长 key。
	h := newHandlers(Deps{Cfg: config.Config{AppEnv: "development", PublicBaseURL: "http://localhost:5173"}})
	for name, body := range map[string]map[string]string{
		"overlong": {"username": strings.Repeat("a", 65), "password": "wrong"},
		"empty":    {"username": "   ", "password": "wrong"},
	} {
		rec := postLoginDirect(t, h, body)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s status = %d body = %s, want 401", name, rec.Code, rec.Body.String())
		}
		if code := errorCode(t, rec); code != "invalid_credentials" {
			t.Fatalf("%s error code = %q, want invalid_credentials", name, code)
		}
	}
	if got := h.loginLimiter.len(); got != 0 {
		t.Fatalf("limiter retained %d entries for rejected usernames, want 0", got)
	}
}

func TestLoginRejectsOversizedBody(t *testing.T) {
	h := newHandlers(Deps{Cfg: config.Config{AppEnv: "development"}})
	rec := postLoginDirect(t, h, map[string]string{
		"username": "alice", "password": strings.Repeat("p", 70<<10),
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body = %q, want 400 for bodies over 64 KiB", rec.Code, rec.Body.String())
	}
}

func TestLoginAndLogoutWriteAuditLogs(t *testing.T) {
	h, pool, _, username, password := newAuthTestServer(t)
	ctx := context.Background()

	if rec := postJSON(t, h, "/api/auth/login", map[string]string{"username": username, "password": "wrong"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d body = %s, want 401", rec.Code, rec.Body.String())
	}
	loginRec := postJSON(t, h, "/api/auth/login", map[string]string{"username": username, "password": password})
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login status = %d body = %s", loginRec.Code, loginRec.Body.String())
	}
	var body struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(loginRec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode login: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	req.AddCookie(loginRec.Result().Cookies()[0])
	req.Header.Set("X-CSRF-Token", body.CSRFToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("logout status = %d body = %s", rec.Code, rec.Body.String())
	}

	for action, want := range map[string]int{
		"auth.login.failed":  1,
		"auth.login.success": 1,
		"auth.logout":        1,
	} {
		var got int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = $1`, action).Scan(&got); err != nil {
			t.Fatalf("audit query %s: %v", action, err)
		}
		if got != want {
			t.Fatalf("audit %s count = %d, want %d", action, got, want)
		}
	}
}

func TestSessionCookieAttributes(t *testing.T) {
	prod := newHandlers(Deps{Cfg: config.Config{AppEnv: "production", CookieSecure: true}})
	rec := httptest.NewRecorder()
	prod.setSessionCookie(rec, "raw-token", time.Now().Add(auth.SessionTTL))
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %+v, want 1", cookies)
	}
	c := cookies[0]
	if c.Name != sessionCookieName || c.Value != "raw-token" {
		t.Fatalf("cookie = %s=%s, want %s=raw-token", c.Name, c.Value, sessionCookieName)
	}
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		t.Fatalf("cookie attrs = %+v, want HttpOnly+Secure+SameSiteLax+Path=/", c)
	}
	if c.MaxAge < int(6*24*time.Hour/time.Second) {
		t.Fatalf("MaxAge = %d, want about 7 days", c.MaxAge)
	}

	dev := newHandlers(Deps{Cfg: config.Config{AppEnv: "development"}})
	recDev := httptest.NewRecorder()
	dev.setSessionCookie(recDev, "raw-token", time.Now().Add(auth.SessionTTL))
	if c := recDev.Result().Cookies()[0]; c.Secure {
		t.Fatalf("development cookie must not be Secure over HTTP")
	}

	recClear := httptest.NewRecorder()
	prod.clearSessionCookie(recClear)
	cleared := recClear.Result().Cookies()[0]
	if cleared.Value != "" || cleared.MaxAge >= 0 {
		t.Fatalf("cleared cookie = %+v, want empty value and negative MaxAge", cleared)
	}
	if !cleared.HttpOnly || !cleared.Secure || cleared.Path != "/" {
		t.Fatalf("cleared cookie attrs = %+v", cleared)
	}
}
