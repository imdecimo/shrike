package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/awd-arena/internal/auth"
	"github.com/decimo/awd-arena/internal/config"
	"github.com/decimo/awd-arena/internal/store/db"
	"github.com/decimo/awd-arena/internal/store/storetest"
)

func newTestUserSession(t *testing.T, pool *pgxpool.Pool, q *db.Queries, username, role string) (rawToken, csrf string, userID int64) {
	t.Helper()
	u, err := q.CreateUser(context.Background(), db.CreateUserParams{
		Username: username, PasswordHash: "hash", GlobalRole: role,
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	s, _ := auth.NewSession()
	if err := q.CreateSession(context.Background(), db.CreateSessionParams{
		ID: s.TokenHash, UserID: u.ID, CsrfToken: s.CSRFToken,
		Ip: "", UserAgent: "", ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(auth.SessionTTL), Valid: true},
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return s.RawToken, s.CSRFToken, u.ID
}

func TestMeRequiresSession(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestMeReturnsUserAndCSRF(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	token, csrf, _ := newTestUserSession(t, pool, q, "alice", "user")
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		User struct {
			Username string `json:"username"`
			Role     string `json:"role"`
		} `json:"user"`
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.User.Username != "alice" || body.CSRFToken != csrf {
		t.Fatalf("unexpected body: %+v", body)
	}
}

func TestMeRejectsExpiredAndDisabled(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	token, _, userID := newTestUserSession(t, pool, q, "expired", "user")
	// 过期：直接改写 expires_at。
	if _, err := pool.Exec(context.Background(), `UPDATE sessions SET expires_at = now() - interval '1 second' WHERE user_id = $1`, userID); err != nil {
		t.Fatalf("expire: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired status = %d, want 401", rec.Code)
	}

	token2, _, userID2 := newTestUserSession(t, pool, q, "disabled", "user")
	if err := q.SetUserDisabled(context.Background(), db.SetUserDisabledParams{ID: userID2, Disabled: true}); err != nil {
		t.Fatalf("disable: %v", err)
	}
	req2 := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	req2.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token2})
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("disabled status = %d, want 403", rec2.Code)
	}
}

func TestCSRFProtect(t *testing.T) {
	h := newHandlers(Deps{Cfg: config.Config{AppEnv: "development"}})
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	protected := h.csrfProtect(inner)

	req := httptest.NewRequest(http.MethodPost, "/anything", nil)
	req = req.WithContext(context.WithValue(req.Context(), sessionKey, SessionUser{CSRFToken: "csrf-abc"}))
	rec := httptest.NewRecorder()
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing csrf status = %d, want 403", rec.Code)
	}

	req2 := httptest.NewRequest(http.MethodPost, "/anything", nil)
	req2 = req2.WithContext(context.WithValue(req2.Context(), sessionKey, SessionUser{CSRFToken: "csrf-abc"}))
	req2.Header.Set("X-CSRF-Token", "csrf-abc")
	rec2 := httptest.NewRecorder()
	protected.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNoContent {
		t.Fatalf("valid csrf status = %d, want 204", rec2.Code)
	}
}
