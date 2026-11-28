package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/decimo/awd-arena/internal/auth"
	"github.com/decimo/awd-arena/internal/config"
	"github.com/decimo/awd-arena/internal/store/db"
	"github.com/decimo/awd-arena/internal/store/storetest"
)

func TestSetupConcurrentOnlyOneAdmin(t *testing.T) {
	ctx := context.Background()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{
		AppEnv: "development", AdminBootstrapToken: "setup-token",
	}, Pool: pool, Queries: q})

	// 两个请求用不同用户名：若 advisory lock 或事务内计数缺失，两边都会插入成功，
	// 从而出现 2 个管理员而不是被 username 唯一约束挡成 409。
	usernames := []string{"admin-a", "admin-b"}
	var wg sync.WaitGroup
	recs := make(chan *httptest.ResponseRecorder, len(usernames))
	for _, username := range usernames {
		wg.Add(1)
		go func(username string) {
			defer wg.Done()
			body, _ := json.Marshal(map[string]string{
				"token": "setup-token", "username": username, "password": "a-long-password",
			})
			req := httptest.NewRequest(http.MethodPost, "/api/setup", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			recs <- rec
		}(username)
	}
	wg.Wait()
	close(recs)

	created, conflict := 0, 0
	for rec := range recs {
		switch rec.Code {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
			conflict++
			// 只有「已完成初始化」才是预期冲突；用户名占用的 409 会被误判为并发安全。
			if code := errorCode(t, rec); code != "setup_complete" {
				t.Fatalf("conflict error code = %q, want setup_complete; body = %s", code, rec.Body.String())
			}
		default:
			t.Fatalf("unexpected status %d body = %s", rec.Code, rec.Body.String())
		}
	}
	if created != 1 || conflict != 1 {
		t.Fatalf("created=%d conflict=%d, want 1/1", created, conflict)
	}
	if n, err := q.CountPlatformAdmins(ctx); err != nil || n != 1 {
		t.Fatalf("admin count = %d, %v", n, err)
	}
	var admins int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM users WHERE username IN ('admin-a', 'admin-b')`,
	).Scan(&admins); err != nil {
		t.Fatalf("admin row count: %v", err)
	}
	if admins != 1 {
		t.Fatalf("setup user rows = %d, want exactly one of admin-a/admin-b", admins)
	}
	var audits int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM audit_logs WHERE action = 'platform.setup'`,
	).Scan(&audits); err != nil {
		t.Fatalf("audit count: %v", err)
	}
	if audits != 1 {
		t.Fatalf("platform.setup audit rows = %d, want 1", audits)
	}
}

func TestSetupRequiresTokenAndStopsAfterComplete(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{
		AppEnv: "development", AdminBootstrapToken: "setup-token",
	}, Pool: pool, Queries: q})

	rec := postJSON(t, h, "/api/setup", map[string]string{
		"token": "wrong", "username": "admin", "password": "a-long-password",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong token status = %d, want 403", rec.Code)
	}

	rec = postJSON(t, h, "/api/setup", map[string]string{
		"token": "setup-token", "username": "admin", "password": "a-long-password",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("setup status = %d body = %s", rec.Code, rec.Body.String())
	}

	rec = postJSON(t, h, "/api/setup", map[string]string{
		"token": "setup-token", "username": "admin2", "password": "a-long-password",
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("second setup status = %d, want 409", rec.Code)
	}
}

func TestSetupStatusReportsNeedsSetup(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{
		AppEnv: "development", AdminBootstrapToken: "setup-token",
	}, Pool: pool, Queries: q})

	rec := getJSON(t, h, "/api/setup/status")
	if rec.Code != http.StatusOK {
		t.Fatalf("status code = %d body = %s", rec.Code, rec.Body.String())
	}
	if got := decodeNeedsSetup(t, rec); got != true {
		t.Fatalf("needs_setup = %v, want true", got)
	}

	rec = postJSON(t, h, "/api/setup", map[string]string{
		"token": "setup-token", "username": "admin", "password": "a-long-password",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("setup status = %d body = %s", rec.Code, rec.Body.String())
	}

	rec = getJSON(t, h, "/api/setup/status")
	if rec.Code != http.StatusOK {
		t.Fatalf("status code = %d body = %s", rec.Code, rec.Body.String())
	}
	if got := decodeNeedsSetup(t, rec); got != false {
		t.Fatalf("needs_setup = %v, want false", got)
	}
}

func TestSetupCreatesPlatformAdminWithAudit(t *testing.T) {
	ctx := context.Background()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{
		AppEnv: "development", AdminBootstrapToken: "setup-token",
	}, Pool: pool, Queries: q})

	rec := postJSON(t, h, "/api/setup", map[string]string{
		"token": "setup-token", "username": "  root  ", "password": "a-long-password",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("setup status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		User struct {
			ID       int64  `json:"id"`
			Username string `json:"username"`
			Role     string `json:"role"`
		} `json:"user"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	if body.User.Username != "root" || body.User.Role != "platform_admin" {
		t.Fatalf("response user = %+v, want trimmed root/platform_admin", body.User)
	}

	user, err := q.GetUserByID(ctx, body.User.ID)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	if user.GlobalRole != "platform_admin" {
		t.Fatalf("global role = %q, want platform_admin", user.GlobalRole)
	}
	ok, err := auth.VerifyPassword(user.PasswordHash, "a-long-password")
	if err != nil || !ok {
		t.Fatalf("stored password hash does not verify: %v", err)
	}
	var audits int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM audit_logs WHERE action = 'platform.setup' AND target_type = 'user' AND actor_user_id = $1`,
		user.ID,
	).Scan(&audits); err != nil {
		t.Fatalf("audit count: %v", err)
	}
	if audits != 1 {
		t.Fatalf("platform.setup audit rows = %d, want 1", audits)
	}
}

func TestSetupRejectsEmptyConfiguredToken(t *testing.T) {
	ctx := context.Background()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	rec := postJSON(t, h, "/api/setup", map[string]string{
		"token": "", "username": "admin", "password": "a-long-password",
	})
	if rec.Code != http.StatusForbidden || errorCode(t, rec) != "invalid_token" {
		t.Fatalf("empty configured token: status = %d code = %s body = %s", rec.Code, errorCode(t, rec), rec.Body.String())
	}
	if n, err := q.CountPlatformAdmins(ctx); err != nil || n != 0 {
		t.Fatalf("admin count = %d, %v", n, err)
	}
}

func TestSetupRejectsTakenUsername(t *testing.T) {
	ctx := context.Background()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{
		AppEnv: "development", AdminBootstrapToken: "setup-token",
	}, Pool: pool, Queries: q})

	hash, _ := auth.HashPassword("a-long-password")
	if _, err := q.CreateUser(ctx, db.CreateUserParams{
		Username: "admin", PasswordHash: hash, GlobalRole: "user",
	}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	rec := postJSON(t, h, "/api/setup", map[string]string{
		"token": "setup-token", "username": "admin", "password": "a-long-password",
	})
	if rec.Code != http.StatusConflict || errorCode(t, rec) != "username_taken" {
		t.Fatalf("taken username: status = %d code = %s body = %s", rec.Code, errorCode(t, rec), rec.Body.String())
	}
	if n, err := q.CountPlatformAdmins(ctx); err != nil || n != 0 {
		t.Fatalf("admin count = %d, %v", n, err)
	}
	rec = postJSON(t, h, "/api/setup", map[string]string{
		"token": "setup-token", "username": "root", "password": "a-long-password",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("retry status = %d body = %s", rec.Code, rec.Body.String())
	}
}

func TestSetupWrongTokenAuditsWithoutTokenValue(t *testing.T) {
	ctx := context.Background()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{
		AppEnv: "development", AdminBootstrapToken: "setup-token",
	}, Pool: pool, Queries: q})

	rec := postJSON(t, h, "/api/setup", map[string]string{
		"token": "do-not-log-me", "username": "admin", "password": "a-long-password",
	})
	if rec.Code != http.StatusForbidden || errorCode(t, rec) != "invalid_token" {
		t.Fatalf("wrong token: status = %d code = %s body = %s", rec.Code, errorCode(t, rec), rec.Body.String())
	}

	var count int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM audit_logs WHERE action = 'platform.setup.failed'`,
	).Scan(&count); err != nil {
		t.Fatalf("audit count: %v", err)
	}
	if count != 1 {
		t.Fatalf("platform.setup.failed audit rows = %d, want 1", count)
	}
	var (
		ip     string
		detail []byte
	)
	if err := pool.QueryRow(ctx,
		`SELECT ip, detail FROM audit_logs WHERE action = 'platform.setup.failed'`,
	).Scan(&ip, &detail); err != nil {
		t.Fatalf("select audit row: %v", err)
	}
	if ip != "192.0.2.1" {
		t.Fatalf("audit ip = %q, want 192.0.2.1", ip)
	}
	if strings.Contains(string(detail), "do-not-log-me") {
		t.Fatalf("audit detail leaked the submitted token: %s", detail)
	}
}

func TestSetupRateLimitKeysOnTrustedForwardedHop(t *testing.T) {
	ctx := context.Background()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{
		AppEnv: "development", TrustProxy: true, AdminBootstrapToken: "setup-token",
	}, Pool: pool, Queries: q})

	// 客户端每次伪造不同的 X-Real-IP，但边缘追加的 X-Forwarded-For 最右跳不变：
	// 限流桶必须按后者聚合，否则伪造头能重置每 IP 配额。
	attempt := func(spoofedRealIP string) int {
		body, _ := json.Marshal(map[string]string{
			"token": "wrong", "username": "admin", "password": "a-long-password",
		})
		req := httptest.NewRequest(http.MethodPost, "/api/setup", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", "203.0.113.9")
		req.Header.Set("X-Real-IP", spoofedRealIP)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	for i := 0; i < 10; i++ {
		if code := attempt("198.51.100." + strconv.Itoa(i+1)); code != http.StatusForbidden {
			t.Fatalf("attempt %d status = %d, want 403", i+1, code)
		}
	}
	if code := attempt("198.51.100.200"); code != http.StatusTooManyRequests {
		t.Fatalf("11th attempt status = %d, want 429 (spoofed X-Real-IP must not reset the bucket)", code)
	}

	var distinct int
	if err := pool.QueryRow(ctx,
		`SELECT count(DISTINCT ip) FROM audit_logs WHERE action = 'platform.setup.failed'`,
	).Scan(&distinct); err != nil {
		t.Fatalf("audit ip count: %v", err)
	}
	if distinct != 1 {
		t.Fatalf("distinct audit IPs = %d, want 1 (only the trusted hop)", distinct)
	}
	var ip string
	if err := pool.QueryRow(ctx,
		`SELECT ip FROM audit_logs WHERE action = 'platform.setup.failed' LIMIT 1`,
	).Scan(&ip); err != nil {
		t.Fatalf("select audit ip: %v", err)
	}
	if ip != "203.0.113.9" {
		t.Fatalf("audit ip = %q, want 203.0.113.9", ip)
	}
}

func getJSON(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeNeedsSetup(t *testing.T, rec *httptest.ResponseRecorder) bool {
	t.Helper()
	var body struct {
		NeedsSetup bool `json:"needs_setup"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	return body.NeedsSetup
}
