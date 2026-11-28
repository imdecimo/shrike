package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/decimo/awd-arena/internal/config"
	"github.com/decimo/awd-arena/internal/store/db"
	"github.com/decimo/awd-arena/internal/store/storetest"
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
