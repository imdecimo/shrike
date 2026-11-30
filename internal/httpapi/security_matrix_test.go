package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func TestSecurityMatrix(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})
	ctx := context.Background()
	event := func(name, token string) int64 {
		var id int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO events (name,screen_token,status) VALUES ($1,$2,'paused') RETURNING id`,
			name, token).Scan(&id); err != nil {
			t.Fatalf("event: %v", err)
		}
		return id
	}
	a := event("A", "screen-a")
	b := event("B", "screen-b")
	staff := func(eventID int64, role, name string) string {
		token, _, userID := newTestUserSession(t, pool, q, name, "user")
		if _, err := pool.Exec(ctx,
			`INSERT INTO event_staff (event_id,user_id,role) VALUES ($1,$2,$3)`, eventID, userID, role); err != nil {
			t.Fatalf("staff: %v", err)
		}
		return token
	}
	refA := staff(a, "referee", "ref-a")
	adminA := staff(a, "admin", "admin-a")
	refB := staff(b, "referee", "ref-b")
	playerTok, _, _ := newTestUserSession(t, pool, q, "player", "user")

	paths := []string{
		"/api/admin/events/" + itoa(a) + "/audit",
		"/api/admin/events/" + itoa(a) + "/alerts",
		"/api/admin/events/" + itoa(a) + "/export/scores.csv",
		"/api/admin/events/" + itoa(a) + "/export/submissions.csv",
		"/api/admin/events/" + itoa(a) + "/export/audit.csv",
	}
	allowed := []string{refA, adminA}
	denied := []string{playerTok, refB}
	for _, path := range paths {
		for _, token := range allowed {
			req, _ := http.NewRequest(http.MethodGet, path, nil)
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s as staff = %d: %s", path, rec.Code, rec.Body.String())
			}
		}
		for _, token := range denied {
			req, _ := http.NewRequest(http.MethodGet, path, nil)
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s as outsider = %d, want 403", path, rec.Code)
			}
		}
	}
}
