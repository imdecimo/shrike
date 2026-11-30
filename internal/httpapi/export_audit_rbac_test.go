package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

// TestExportAndAuditRBACMatrix pins the staff boundaries for the audit view and
// all three CSV exports without relying on any other test's fixtures.
func TestExportAndAuditRBACMatrix(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{
		Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ctx := context.Background()

	newEvent := func(name, screenToken string) int64 {
		t.Helper()
		var id int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO events (name,screen_token,status) VALUES ($1,$2,'finished') RETURNING id`,
			name, screenToken).Scan(&id); err != nil {
			t.Fatalf("insert event %s: %v", name, err)
		}
		return id
	}
	eventA := newEvent("rbac-a", "screen-rbac-a")
	eventB := newEvent("rbac-b", "screen-rbac-b")

	refATok, _, refAID := newTestUserSession(t, pool, q, "rbac-ref-a", "user")
	adminATok, _, adminAID := newTestUserSession(t, pool, q, "rbac-admin-a", "user")
	refBTok, _, refBID := newTestUserSession(t, pool, q, "rbac-ref-b", "user")
	playerTok, _, _ := newTestUserSession(t, pool, q, "rbac-player", "user")
	platformTok, _, _ := newTestUserSession(t, pool, q, "rbac-platform", "platform_admin")

	for _, staff := range []struct {
		eventID int64
		userID  int64
		role    string
	}{
		{eventA, refAID, "referee"},
		{eventA, adminAID, "admin"},
		{eventB, refBID, "referee"},
	} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO event_staff (event_id,user_id,role) VALUES ($1,$2,$3)`,
			staff.eventID, staff.userID, staff.role); err != nil {
			t.Fatalf("insert staff %s on %d: %v", staff.role, staff.eventID, err)
		}
	}
	// One audit row per event so the audit view has something to return.
	if _, err := pool.Exec(ctx,
		`INSERT INTO audit_logs (event_id, action, detail, ip) VALUES ($1,'event.status_changed','{}','127.0.0.1'),($2,'event.status_changed','{}','127.0.0.1')`,
		eventA, eventB); err != nil {
		t.Fatalf("insert audit rows: %v", err)
	}

	endpoints := func(eventID int64) map[string]string {
		e := strconv.FormatInt(eventID, 10)
		return map[string]string{
			"audit":       "/api/admin/audit?event_id=" + e,
			"scores":      "/api/admin/events/" + e + "/export/scores.csv",
			"submissions": "/api/admin/events/" + e + "/export/submissions.csv",
			"audit.csv":   "/api/admin/events/" + e + "/export/audit.csv",
		}
	}

	get := func(token, path string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	cases := []struct {
		name  string
		token string
		event int64
		want  int
	}{
		{"referee of A sees A", refATok, eventA, http.StatusOK},
		{"admin of A sees A", adminATok, eventA, http.StatusOK},
		{"platform admin sees A", platformTok, eventA, http.StatusOK},
		{"referee of A cannot see B", refATok, eventB, http.StatusForbidden},
		{"admin of A cannot see B", adminATok, eventB, http.StatusForbidden},
		{"referee of B cannot see A", refBTok, eventA, http.StatusForbidden},
		{"player cannot see A", playerTok, eventA, http.StatusForbidden},
	}
	for _, tc := range cases {
		for kind, path := range endpoints(tc.event) {
			t.Run(tc.name+"/"+kind, func(t *testing.T) {
				if got := get(tc.token, path); got != tc.want {
					t.Fatalf("GET %s = %d, want %d", path, got, tc.want)
				}
			})
		}
	}
}
