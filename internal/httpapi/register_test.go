package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/awd-arena/internal/auth"
	"github.com/decimo/awd-arena/internal/config"
	"github.com/decimo/awd-arena/internal/store/db"
	"github.com/decimo/awd-arena/internal/store/storetest"
)

func TestRegisterAndCaseInsensitiveDuplicate(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	rec := postJSON(t, h, "/api/auth/register", map[string]string{
		"username": "Bob", "password": "a-long-password",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("register status = %d body = %s", rec.Code, rec.Body.String())
	}

	rec = postJSON(t, h, "/api/auth/register", map[string]string{
		"username": "bob", "password": "another-long-password",
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate status = %d, want 409", rec.Code)
	}
}

func TestRegisterRespectsSetting(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	if err := q.UpsertSetting(context.Background(), db.UpsertSettingParams{
		Key: "allow_public_signup", Value: []byte("false"),
	}); err != nil {
		t.Fatalf("UpsertSetting: %v", err)
	}
	rec := postJSON(t, h, "/api/auth/register", map[string]string{
		"username": "carol", "password": "a-long-password",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestRegisterAllowsWhenSettingMissingOrUnparsable(t *testing.T) {
	ctx := context.Background()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	if _, err := pool.Exec(ctx, `DELETE FROM settings WHERE key = 'allow_public_signup'`); err != nil {
		t.Fatalf("delete setting: %v", err)
	}
	rec := postJSON(t, h, "/api/auth/register", map[string]string{
		"username": "carol", "password": "a-long-password",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("missing setting: status = %d, want 201; body = %s", rec.Code, rec.Body.String())
	}

	if err := q.UpsertSetting(ctx, db.UpsertSettingParams{
		Key: "allow_public_signup", Value: []byte(`"not-a-bool"`),
	}); err != nil {
		t.Fatalf("UpsertSetting: %v", err)
	}
	rec = postJSON(t, h, "/api/auth/register", map[string]string{
		"username": "dave", "password": "a-long-password",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("unparsable setting: status = %d, want 201; body = %s", rec.Code, rec.Body.String())
	}
}

func TestRegisterAllowsWhenSettingNull(t *testing.T) {
	ctx := context.Background()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	if err := q.UpsertSetting(ctx, db.UpsertSettingParams{
		Key: "allow_public_signup", Value: []byte("null"),
	}); err != nil {
		t.Fatalf("UpsertSetting: %v", err)
	}
	rec := postJSON(t, h, "/api/auth/register", map[string]string{
		"username": "erin", "password": "a-long-password",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("null setting: status = %d, want 201; body = %s", rec.Code, rec.Body.String())
	}
}

func TestRegisterRateLimited(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	for i := 1; i <= registerAttemptsPerMinute; i++ {
		rec := postJSON(t, h, "/api/auth/register", map[string]string{
			"username": fmt.Sprintf("ratelimit%02d", i), "password": "a-long-password",
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("registration %d: status = %d body = %s", i, rec.Code, rec.Body.String())
		}
	}
	rec := postJSON(t, h, "/api/auth/register", map[string]string{
		"username": "ratelimit11", "password": "a-long-password",
	})
	if rec.Code != http.StatusTooManyRequests || errorCode(t, rec) != "rate_limited" {
		t.Fatalf("over-limit registration: status = %d code = %s body = %s", rec.Code, errorCode(t, rec), rec.Body.String())
	}
}

func TestChangePasswordRateLimited(t *testing.T) {
	ctx := context.Background()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	hash, _ := auth.HashPassword("old-password-123")
	user, err := q.CreateUser(ctx, db.CreateUserParams{
		Username: "alice", PasswordHash: hash, GlobalRole: "user",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	s := createTestSession(t, q, user.ID)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	for i := 1; i <= passwordAttemptsPerMinute; i++ {
		rec := postPasswordChange(t, h, s, "wrong-password", "new-password-456")
		if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "invalid_credentials" {
			t.Fatalf("attempt %d: status = %d code = %s body = %s", i, rec.Code, errorCode(t, rec), rec.Body.String())
		}
	}
	rec := postPasswordChange(t, h, s, "wrong-password", "new-password-456")
	if rec.Code != http.StatusTooManyRequests || errorCode(t, rec) != "rate_limited" {
		t.Fatalf("over-limit change password: status = %d code = %s body = %s", rec.Code, errorCode(t, rec), rec.Body.String())
	}

	updated, _ := q.GetUserByID(ctx, user.ID)
	ok, err := auth.VerifyPassword(updated.PasswordHash, "old-password-123")
	if err != nil || !ok {
		t.Fatalf("password changed by rejected attempts: %v", err)
	}
}

func TestChangePassword(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	hash, _ := auth.HashPassword("old-password-123")
	user, err := q.CreateUser(context.Background(), db.CreateUserParams{
		Username: "alice", PasswordHash: hash, GlobalRole: "user",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	s, _ := auth.NewSession()
	if err := q.CreateSession(context.Background(), db.CreateSessionParams{
		ID: s.TokenHash, UserID: user.ID, CsrfToken: s.CSRFToken,
		Ip: "", UserAgent: "", ExpiresAt: pgtype.Timestamptz{Time: nowPlusSessionTTL(), Valid: true},
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	raw, _ := json.Marshal(map[string]string{
		"current_password": "old-password-123", "new_password": "new-password-456",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/auth/password", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", s.CSRFToken)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: s.RawToken})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("change password status = %d body = %s", rec.Code, rec.Body.String())
	}

	updated, _ := q.GetUserByID(context.Background(), user.ID)
	ok, err := auth.VerifyPassword(updated.PasswordHash, "new-password-456")
	if err != nil || !ok {
		t.Fatalf("new password not stored: %v", err)
	}
}

func TestRegisterValidationAndAudit(t *testing.T) {
	ctx := context.Background()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	cases := []struct {
		name     string
		body     map[string]string
		wantCode string
	}{
		{"short username", map[string]string{"username": "ab", "password": "a-long-password"}, "invalid_username"},
		{"bad username chars", map[string]string{"username": "bad name!", "password": "a-long-password"}, "invalid_username"},
		{"long username", map[string]string{"username": strings.Repeat("a", 33), "password": "a-long-password"}, "invalid_username"},
		{"short password", map[string]string{"username": "dave", "password": "short"}, "invalid_password"},
		{"long password", map[string]string{"username": "dave", "password": strings.Repeat("x", 129)}, "invalid_password"},
	}
	for _, tc := range cases {
		rec := postJSON(t, h, "/api/auth/register", tc.body)
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != tc.wantCode {
			t.Fatalf("%s: status = %d code = %s body = %s", tc.name, rec.Code, errorCode(t, rec), rec.Body.String())
		}
	}

	rec := postJSON(t, h, "/api/auth/register", map[string]string{
		"username": "  dave  ", "password": "a-long-password",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("register status = %d body = %s", rec.Code, rec.Body.String())
	}
	var stored string
	if err := pool.QueryRow(ctx, `SELECT username FROM users WHERE username = 'dave'`).Scan(&stored); err != nil {
		t.Fatalf("stored username query: %v", err)
	}
	if stored != "dave" {
		t.Fatalf("stored username = %q, want trimmed %q", stored, "dave")
	}
	var audits int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM audit_logs WHERE action = 'auth.register' AND target_type = 'user'`,
	).Scan(&audits); err != nil {
		t.Fatalf("audit count: %v", err)
	}
	if audits != 1 {
		t.Fatalf("auth.register audit rows = %d, want 1", audits)
	}
}

func TestChangePasswordRevokesOtherSessionsAndAudits(t *testing.T) {
	ctx := context.Background()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	hash, _ := auth.HashPassword("old-password-123")
	user, err := q.CreateUser(ctx, db.CreateUserParams{
		Username: "alice", PasswordHash: hash, GlobalRole: "user",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	current := createTestSession(t, q, user.ID)
	other := createTestSession(t, q, user.ID)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	rec := postPasswordChange(t, h, current, "old-password-123", "new-password-456")
	if rec.Code != http.StatusOK {
		t.Fatalf("change password status = %d body = %s", rec.Code, rec.Body.String())
	}
	var remaining int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM sessions WHERE user_id = $1`, user.ID).Scan(&remaining); err != nil {
		t.Fatalf("session count: %v", err)
	}
	if remaining != 1 {
		t.Fatalf("sessions after change = %d, want only the current one", remaining)
	}
	var currentAlive int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM sessions WHERE id = $1`, current.TokenHash).Scan(&currentAlive); err != nil {
		t.Fatalf("current session query: %v", err)
	}
	if currentAlive != 1 {
		t.Fatalf("current session was revoked")
	}
	var otherAlive int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM sessions WHERE id = $1`, other.TokenHash).Scan(&otherAlive); err != nil {
		t.Fatalf("other session query: %v", err)
	}
	if otherAlive != 0 {
		t.Fatalf("other session survived password change")
	}
	var audits int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM audit_logs WHERE action = 'auth.password.changed' AND actor_user_id = $1`, user.ID,
	).Scan(&audits); err != nil {
		t.Fatalf("audit count: %v", err)
	}
	if audits != 1 {
		t.Fatalf("auth.password.changed audit rows = %d, want 1", audits)
	}

	rec = postPasswordChange(t, h, current, "old-password-123", "another-long-password")
	if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "invalid_credentials" {
		t.Fatalf("wrong current password: status = %d code = %s", rec.Code, errorCode(t, rec))
	}
	updated, _ := q.GetUserByID(ctx, user.ID)
	ok, err := auth.VerifyPassword(updated.PasswordHash, "new-password-456")
	if err != nil || !ok {
		t.Fatalf("password changed by rejected request: %v", err)
	}
}

func createTestSession(t *testing.T, q *db.Queries, userID int64) auth.NewSessionData {
	t.Helper()
	s, err := auth.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if err := q.CreateSession(context.Background(), db.CreateSessionParams{
		ID: s.TokenHash, UserID: userID, CsrfToken: s.CSRFToken,
		Ip: "", UserAgent: "", ExpiresAt: pgtype.Timestamptz{Time: nowPlusSessionTTL(), Valid: true},
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return s
}

func postPasswordChange(t *testing.T, h http.Handler, s auth.NewSessionData, current, next string) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"current_password": current, "new_password": next})
	req := httptest.NewRequest(http.MethodPost, "/api/auth/password", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", s.CSRFToken)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: s.RawToken})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func nowPlusSessionTTL() time.Time { return time.Now().Add(auth.SessionTTL) }
