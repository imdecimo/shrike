package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/realtime"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func newBulletinEnv(t *testing.T) (*pgxpool.Pool, *db.Queries, *realtime.Hub, http.Handler, int64) {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	hub := realtime.New(64, 8)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q, Hub: hub})
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status) VALUES ('bulletins','screen-bulletins','running') RETURNING id`).
		Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	return pool, q, hub, h, eventID
}

func adminBulletinsPath(eventID int64) string {
	return "/api/admin/events/" + strconv.FormatInt(eventID, 10) + "/bulletins"
}

func publicBulletinsPath(eventID int64) string {
	return "/api/events/" + strconv.FormatInt(eventID, 10) + "/bulletins"
}

func decodeBulletin(t *testing.T, rec *httptest.ResponseRecorder) bulletinView {
	t.Helper()
	var body struct {
		Bulletin bulletinView `json:"bulletin"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode bulletin: %v body=%s", err, rec.Body.String())
	}
	return body.Bulletin
}

func decodeBulletinList(t *testing.T, rec *httptest.ResponseRecorder) []bulletinView {
	t.Helper()
	var body struct {
		Bulletins []bulletinView `json:"bulletins"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode bulletins: %v body=%s", err, rec.Body.String())
	}
	return body.Bulletins
}

func nextBulletinEvent(t *testing.T, sub *realtime.Subscriber) realtime.Bulletins {
	t.Helper()
	select {
	case ev := <-sub.Events():
		payload, ok := ev.Data.(realtime.Bulletins)
		if !ok {
			t.Fatalf("bulletin event data = %T", ev.Data)
		}
		return payload
	case <-time.After(2 * time.Second):
		t.Fatalf("no bulletin event")
		return realtime.Bulletins{}
	}
}

func expectNoBulletinEvent(t *testing.T, sub *realtime.Subscriber) {
	t.Helper()
	select {
	case ev := <-sub.Events():
		t.Fatalf("unexpected event: %+v", ev)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestBulletinsDraftInvisibleUntilPublished(t *testing.T) {
	pool, q, hub, h, eventID := newBulletinEnv(t)
	token, csrf, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	sub, _, _, err := hub.Subscribe(context.Background(), eventID, []string{"bulletins"}, 0)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer sub.Close()

	draft := postJSONCSRF(t, h, adminBulletinsPath(eventID), token, csrf, map[string]any{
		"title": "维护通知", "body": "十分钟后开始", "severity": "warning", "published": false,
	})
	if draft.Code != http.StatusCreated {
		t.Fatalf("create draft status = %d: %s", draft.Code, draft.Body.String())
	}
	created := decodeBulletin(t, draft)
	if created.PublishedAt != nil {
		t.Fatalf("draft published_at = %v", created.PublishedAt)
	}
	expectNoBulletinEvent(t, sub)

	pub := httptest.NewRequest(http.MethodGet, publicBulletinsPath(eventID), nil)
	pubRec := httptest.NewRecorder()
	h.ServeHTTP(pubRec, pub)
	if pubRec.Code != http.StatusOK {
		t.Fatalf("public list status = %d: %s", pubRec.Code, pubRec.Body.String())
	}
	if got := decodeBulletinList(t, pubRec); len(got) != 0 {
		t.Fatalf("public bulletins = %+v", got)
	}

	published := postJSONCSRF(t, h, adminBulletinsPath(eventID)+"/"+strconv.FormatInt(created.ID, 10)+"/publish", token, csrf, nil)
	if published.Code != http.StatusOK {
		t.Fatalf("publish status = %d: %s", published.Code, published.Body.String())
	}
	if view := decodeBulletin(t, published); view.PublishedAt == nil {
		t.Fatalf("published bulletin = %+v", view)
	}
	payload := nextBulletinEvent(t, sub)
	if len(payload.Bulletins) != 1 || payload.Bulletins[0].Title != "维护通知" {
		t.Fatalf("bulletin event = %+v", payload)
	}

	again := postJSONCSRF(t, h, adminBulletinsPath(eventID)+"/"+strconv.FormatInt(created.ID, 10)+"/publish", token, csrf, nil)
	if again.Code != http.StatusOK {
		t.Fatalf("republish status = %d: %s", again.Code, again.Body.String())
	}

	pubRec = httptest.NewRecorder()
	h.ServeHTTP(pubRec, httptest.NewRequest(http.MethodGet, publicBulletinsPath(eventID), nil))
	got := decodeBulletinList(t, pubRec)
	if len(got) != 1 || got[0].Title != "维护通知" || got[0].Severity != "warning" {
		t.Fatalf("public bulletins = %+v", got)
	}
}

func TestBulletinsRBAC(t *testing.T) {
	pool, q, _, h, eventID := newBulletinEnv(t)
	ctx := context.Background()

	memberToken, memberCSRF, memberID := newTestUserSession(t, pool, q, "player", "user")
	var teamID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','invite-blue','approved') RETURNING id`,
		eventID).Scan(&teamID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO team_members (team_id,user_id,event_id,role) VALUES ($1,$2,$3,'member')`,
		teamID, memberID, eventID); err != nil {
		t.Fatalf("insert team member: %v", err)
	}

	rec := postJSONCSRF(t, h, adminBulletinsPath(eventID), memberToken, memberCSRF, map[string]any{
		"title": "x", "body": "y", "published": true,
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("team member create status = %d: %s", rec.Code, rec.Body.String())
	}

	refToken, refCSRF, refID := newTestUserSession(t, pool, q, "ref", "user")
	if _, err := pool.Exec(ctx,
		`INSERT INTO event_staff (event_id,user_id,role) VALUES ($1,$2,'referee')`, eventID, refID); err != nil {
		t.Fatalf("insert event staff: %v", err)
	}
	rec = doSessionRequest(t, h, http.MethodGet, adminBulletinsPath(eventID), nil, refToken, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("referee list status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = postJSONCSRF(t, h, adminBulletinsPath(eventID), refToken, refCSRF, map[string]any{
		"title": "x", "body": "y", "published": true,
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("referee create status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestBulletinsValidation(t *testing.T) {
	pool, q, _, h, eventID := newBulletinEnv(t)
	token, csrf, _ := newTestUserSession(t, pool, q, "root", "platform_admin")

	rec := postJSONCSRF(t, h, adminBulletinsPath(eventID), token, csrf, map[string]any{
		"title": "  ", "body": "内容",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty title status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = postJSONCSRF(t, h, adminBulletinsPath(eventID), token, csrf, map[string]any{
		"title": "标题", "body": "内容", "severity": "urgent",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad severity status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestBulletinsUpdateAndDelete(t *testing.T) {
	pool, q, hub, h, eventID := newBulletinEnv(t)
	token, csrf, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	sub, _, _, err := hub.Subscribe(context.Background(), eventID, []string{"bulletins"}, 0)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer sub.Close()

	rec := postJSONCSRF(t, h, adminBulletinsPath(eventID), token, csrf, map[string]any{
		"title": "开始", "body": "比赛开始", "severity": "info", "published": true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d: %s", rec.Code, rec.Body.String())
	}
	created := decodeBulletin(t, rec)
	nextBulletinEvent(t, sub)

	itemPath := adminBulletinsPath(eventID) + "/" + strconv.FormatInt(created.ID, 10)
	rec = doSessionRequest(t, h, http.MethodPatch, itemPath, map[string]any{
		"title": "开始（更新）", "body": "比赛已开始", "severity": "critical",
	}, token, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("update status = %d: %s", rec.Code, rec.Body.String())
	}
	payload := nextBulletinEvent(t, sub)
	if len(payload.Bulletins) != 1 || payload.Bulletins[0].Title != "开始（更新）" {
		t.Fatalf("update event = %+v", payload)
	}

	pubRec := httptest.NewRecorder()
	h.ServeHTTP(pubRec, httptest.NewRequest(http.MethodGet, publicBulletinsPath(eventID), nil))
	got := decodeBulletinList(t, pubRec)
	if len(got) != 1 || got[0].Title != "开始（更新）" || got[0].Severity != "critical" {
		t.Fatalf("public bulletins after update = %+v", got)
	}

	rec = doSessionRequest(t, h, http.MethodDelete, itemPath, nil, token, csrf)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d: %s", rec.Code, rec.Body.String())
	}
	payload = nextBulletinEvent(t, sub)
	if payload.DeletedID != created.ID || len(payload.Bulletins) != 0 {
		t.Fatalf("delete event = %+v", payload)
	}

	pubRec = httptest.NewRecorder()
	h.ServeHTTP(pubRec, httptest.NewRequest(http.MethodGet, publicBulletinsPath(eventID), nil))
	if got := decodeBulletinList(t, pubRec); len(got) != 0 {
		t.Fatalf("public bulletins after delete = %+v", got)
	}
}
