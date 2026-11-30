package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func TestAuditWritesActorlessRecord(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := newHandlers(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	req.RemoteAddr = "203.0.113.7:4321"

	h.audit(req, nil, "auth.login.failed", "", "", map[string]string{"username": "alice"})

	var count int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs`).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 1 {
		t.Fatalf("audit rows = %d, want 1", count)
	}

	var (
		actorID    *int64
		action     string
		targetType *string
		targetID   *string
		detail     []byte
		ip         string
	)
	if err := pool.QueryRow(context.Background(),
		`SELECT actor_user_id, action, target_type, target_id, detail, ip FROM audit_logs`).
		Scan(&actorID, &action, &targetType, &targetID, &detail, &ip); err != nil {
		t.Fatalf("select audit row: %v", err)
	}
	if action != "auth.login.failed" {
		t.Fatalf("action = %q, want auth.login.failed", action)
	}
	if actorID != nil {
		t.Fatalf("actor_user_id = %d, want NULL", *actorID)
	}
	if targetType != nil || targetID != nil {
		t.Fatalf("target fields = %v/%v, want NULL", targetType, targetID)
	}
	if ip != "203.0.113.7" {
		t.Fatalf("ip = %q, want 203.0.113.7", ip)
	}
	var detailMap map[string]string
	if err := json.Unmarshal(detail, &detailMap); err != nil {
		t.Fatalf("detail = %s, not a JSON object: %v", detail, err)
	}
	if detailMap["username"] != "alice" {
		t.Fatalf("detail = %s, want username=alice", detail)
	}
}

func TestAuditFallsBackOnUnmarshalableDetail(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	var logs bytes.Buffer
	h := newHandlers(Deps{
		Cfg: config.Config{AppEnv: "development"}, Logger: slog.New(slog.NewTextHandler(&logs, nil)),
		Pool: pool, Queries: q,
	})

	req := httptest.NewRequest(http.MethodPost, "/api/admin/users", nil)
	req.RemoteAddr = "198.51.100.9:1234"

	h.audit(req, nil, "admin.user.disabled", "user", "42", map[string]any{"bad": make(chan int)})

	var count int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs`).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 1 {
		t.Fatalf("audit rows = %d, want 1 (marshal failure must still be recorded)", count)
	}
	var detail []byte
	if err := pool.QueryRow(context.Background(), `SELECT detail FROM audit_logs`).Scan(&detail); err != nil {
		t.Fatalf("select detail: %v", err)
	}
	if string(detail) != `{"error": "detail_marshal_failed"}` && !strings.Contains(string(detail), "detail_marshal_failed") {
		t.Fatalf("detail = %s, want fallback marker detail_marshal_failed", detail)
	}
	if !strings.Contains(logs.String(), "audit detail marshal failed") {
		t.Fatalf("marshal failure was not logged, log = %q", logs.String())
	}
}

type auditEnv struct {
	h          http.Handler
	pool       *pgxpool.Pool
	eventID    int64
	adminToken string
	refToken   string
	playerTok  string
}

func newAuditEnv(t *testing.T) auditEnv {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status) VALUES ('audit','screen-audit','finished') RETURNING id`,
	).Scan(&eventID); err != nil {
		t.Fatalf("event: %v", err)
	}
	adminTok, _, adminID := newTestUserSession(t, pool, q, "boss", "platform_admin")
	refTok, _, refID := newTestUserSession(t, pool, q, "ref", "user")
	playerTok, _, _ := newTestUserSession(t, pool, q, "player", "user")
	if _, err := pool.Exec(ctx,
		`INSERT INTO event_staff (event_id,user_id,role) VALUES ($1,$2,'referee')`, eventID, refID); err != nil {
		t.Fatalf("staff: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO audit_logs (actor_user_id,event_id,action,target_type,target_id,detail,ip)
		 VALUES ($1,$2,'event.status_changed','event',$3,'{"from":"running"}','127.0.0.1')`,
		adminID, eventID, "7"); err != nil {
		t.Fatalf("audit: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO audit_logs (actor_user_id,event_id,action,detail,ip)
		 VALUES ($1,$2,'score.adjusted','{"points":5}','10.0.0.1')`, adminID, eventID); err != nil {
		t.Fatalf("audit2: %v", err)
	}
	return auditEnv{h: h, pool: pool, eventID: eventID, adminToken: adminTok, refToken: refTok, playerTok: playerTok}
}

func (e auditEnv) get(t *testing.T, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func TestEventAuditScopedToEvent(t *testing.T) {
	env := newAuditEnv(t)
	path := "/api/admin/audit?event_id=" + strconv.FormatInt(env.eventID, 10)
	rec := env.get(t, path, env.refToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("referee audit = %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Entries []auditEntryView `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Entries) != 2 {
		t.Fatalf("entries = %+v", body.Entries)
	}
	if body.Entries[0].ActorUsername != "boss" || body.Entries[0].Action != "score.adjusted" {
		t.Fatalf("newest first = %+v", body.Entries[0])
	}
	var detail map[string]any
	if err := json.Unmarshal(body.Entries[0].Detail, &detail); err != nil {
		t.Fatalf("detail decode: %v", err)
	}
	if _, leaked := detail["points"]; !leaked {
		t.Fatalf("detail not passed through: %+v", body.Entries[0].Detail)
	}
	if rec := env.get(t, path, env.playerTok); rec.Code != http.StatusForbidden {
		t.Fatalf("player audit = %d, want 403", rec.Code)
	}
}

func TestGlobalAuditRequiresPlatformAdmin(t *testing.T) {
	env := newAuditEnv(t)
	rec := env.get(t, "/api/admin/audit", env.refToken)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("referee global audit = %d, want 403", rec.Code)
	}
	rec = env.get(t, "/api/admin/audit", env.adminToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin global audit = %d: %s", rec.Code, rec.Body.String())
	}
}
