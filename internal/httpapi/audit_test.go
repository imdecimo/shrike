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
	h            http.Handler
	pool         *pgxpool.Pool
	eventID      int64
	otherEventID int64
	adminToken   string
	refToken     string
	playerTok    string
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
	var otherEventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status) VALUES ('other','screen-other','finished') RETURNING id`,
	).Scan(&otherEventID); err != nil {
		t.Fatalf("other event: %v", err)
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
	// A row on a different event: a dropped event_id filter would surface it.
	if _, err := pool.Exec(ctx,
		`INSERT INTO audit_logs (actor_user_id,event_id,action,detail,ip)
		 VALUES ($1,$2,'event.status_changed','{}','10.0.0.2')`, adminID, otherEventID); err != nil {
		t.Fatalf("audit other: %v", err)
	}
	return auditEnv{
		h: h, pool: pool, eventID: eventID, otherEventID: otherEventID,
		adminToken: adminTok, refToken: refTok, playerTok: playerTok,
	}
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
		summary := make([]string, 0, len(body.Entries))
		for _, entry := range body.Entries {
			event := "null"
			if entry.EventID != nil {
				event = strconv.FormatInt(*entry.EventID, 10)
			}
			summary = append(summary, entry.Action+"@"+event)
		}
		t.Fatalf("entries = %v, want 2 rows of event %d", summary, env.eventID)
	}
	for _, entry := range body.Entries {
		if entry.EventID == nil || *entry.EventID != env.eventID {
			t.Fatalf("entry %d leaked event %v, want %d", entry.ID, entry.EventID, env.eventID)
		}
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

type auditPage struct {
	Entries      []auditEntryView `json:"entries"`
	NextBeforeID *int64           `json:"next_before_id"`
}

func TestAuditPaginationAndFilter(t *testing.T) {
	env := newAuditEnv(t)
	ctx := context.Background()
	if _, err := env.pool.Exec(ctx, `DELETE FROM audit_logs`); err != nil {
		t.Fatalf("clear audit: %v", err)
	}
	actions := []string{
		"score.adjusted", "event.status_changed", "score.adjusted", "event.status_changed", "score.adjusted",
	}
	ids := make([]int64, 0, len(actions))
	for _, action := range actions {
		var id int64
		if err := env.pool.QueryRow(ctx,
			`INSERT INTO audit_logs (event_id,action,detail,ip) VALUES ($1,$2,'{}','10.0.0.1') RETURNING id`,
			env.eventID, action).Scan(&id); err != nil {
			t.Fatalf("seed %s: %v", action, err)
		}
		ids = append(ids, id)
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO audit_logs (event_id,action,detail,ip) VALUES ($1,'other.event','{}','')`,
		env.otherEventID); err != nil {
		t.Fatalf("seed other event: %v", err)
	}

	base := "/api/admin/audit?event_id=" + strconv.FormatInt(env.eventID, 10)
	fetch := func(path string) auditPage {
		rec := env.get(t, path, env.adminToken)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", path, rec.Code, rec.Body.String())
		}
		var page auditPage
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		for _, entry := range page.Entries {
			if entry.EventID == nil || *entry.EventID != env.eventID {
				t.Fatalf("entry %d leaked event %v, want %d", entry.ID, entry.EventID, env.eventID)
			}
		}
		return page
	}
	entryIDs := func(page auditPage) []int64 {
		out := make([]int64, 0, len(page.Entries))
		for _, entry := range page.Entries {
			out = append(out, entry.ID)
		}
		return out
	}
	equalIDs := func(got []int64, want ...int64) bool {
		if len(got) != len(want) {
			return false
		}
		for i := range want {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	}

	// Newest first, two per page, cursor carried by next_before_id.
	page1 := fetch(base + "&limit=2")
	if got := entryIDs(page1); !equalIDs(got, ids[4], ids[3]) {
		t.Fatalf("page1 ids = %v, want %v", got, []int64{ids[4], ids[3]})
	}
	if page1.NextBeforeID == nil || *page1.NextBeforeID != ids[3] {
		t.Fatalf("page1 next = %v, want %d", page1.NextBeforeID, ids[3])
	}

	page2 := fetch(base + "&limit=2&before_id=" + strconv.FormatInt(*page1.NextBeforeID, 10))
	if got := entryIDs(page2); !equalIDs(got, ids[2], ids[1]) {
		t.Fatalf("page2 ids = %v, want %v", got, []int64{ids[2], ids[1]})
	}
	if page2.NextBeforeID == nil || *page2.NextBeforeID != ids[1] {
		t.Fatalf("page2 next = %v, want %d", page2.NextBeforeID, ids[1])
	}

	// Only one row left: a partial page ends the cursor.
	page3 := fetch(base + "&limit=2&before_id=" + strconv.FormatInt(*page2.NextBeforeID, 10))
	if got := entryIDs(page3); !equalIDs(got, ids[0]) {
		t.Fatalf("page3 ids = %v, want %v", got, []int64{ids[0]})
	}
	if page3.NextBeforeID != nil {
		t.Fatalf("page3 next = %d, want null", *page3.NextBeforeID)
	}

	filtered := fetch(base + "&action=score.adjusted")
	if len(filtered.Entries) != 3 {
		t.Fatalf("filtered entries = %+v", filtered.Entries)
	}
	for _, entry := range filtered.Entries {
		if entry.Action != "score.adjusted" {
			t.Fatalf("filter leaked action %q", entry.Action)
		}
	}

	for _, raw := range []string{"0", "201"} {
		rec := env.get(t, base+"&limit="+raw, env.adminToken)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("limit=%s = %d, want 400", raw, rec.Code)
		}
		var body errorBody
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode limit=%s: %v", raw, err)
		}
		if body.Error.Code != "bad_limit" {
			t.Fatalf("limit=%s code = %q, want bad_limit", raw, body.Error.Code)
		}
	}
}
