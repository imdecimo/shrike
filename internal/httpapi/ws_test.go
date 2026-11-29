package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/realtime"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func newWSEnv(t *testing.T) (*pgxpool.Pool, *db.Queries, *realtime.Hub, http.Handler, int64, string) {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	hub := realtime.New(64, 8)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q, Hub: hub})
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status) VALUES ('ws','screen-ws','running') RETURNING id`).
		Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	token, _, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	return pool, q, hub, h, eventID, token
}

func dialWS(t *testing.T, h http.Handler, path, cookie string) *websocket.Conn {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	header := http.Header{}
	if cookie != "" {
		header.Set("Cookie", sessionCookieName+"="+cookie)
	}
	conn, resp, err := websocket.DefaultDialer.Dial(strings.Replace(srv.URL, "http", "ws", 1)+path, header)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("dial %s: %v (status %d)", path, err, status)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func readWS(t *testing.T, conn *websocket.Conn) wsMessage {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var msg wsMessage
	if err := conn.ReadJSON(&msg); err != nil {
		t.Fatalf("read ws: %v", err)
	}
	return msg
}

func TestWSSubscribeSnapshotAndEvent(t *testing.T) {
	_, _, hub, h, eventID, token := newWSEnv(t)
	path := "/api/ws?event_id=" + strconv.FormatInt(eventID, 10) + "&topics=scoreboard"
	conn := dialWS(t, h, path, token)
	first := readWS(t, conn)
	if first.Type != "snapshot" || first.Topic != "scoreboard" {
		t.Fatalf("first frame = %+v", first)
	}
	hub.Publish(eventID, "scoreboard", map[string]any{"team_id": 1})
	second := readWS(t, conn)
	if second.Type != "event" || second.Topic != "scoreboard" || second.Seq == 0 {
		t.Fatalf("second frame = %+v", second)
	}
}

func TestWSReplaysSince(t *testing.T) {
	_, _, hub, h, eventID, token := newWSEnv(t)
	hub.Publish(eventID, "round", "a")
	hub.Publish(eventID, "round", "b")
	seq := hub.CurrentSeq(eventID)
	path := "/api/ws?event_id=" + strconv.FormatInt(eventID, 10) + "&topics=round&since=" + strconv.FormatUint(seq-1, 10)
	conn := dialWS(t, h, path, token)
	msg := readWS(t, conn)
	if msg.Type != "event" || msg.Seq != seq {
		t.Fatalf("replay frame = %+v", msg)
	}
}

func TestWSReconnectReplaysMissedEvents(t *testing.T) {
	_, _, hub, h, eventID, token := newWSEnv(t)
	path := "/api/ws?event_id=" + strconv.FormatInt(eventID, 10) + "&topics=round"
	conn := dialWS(t, h, path, token)
	if msg := readWS(t, conn); msg.Type != "snapshot" {
		t.Fatalf("first frame = %+v", msg)
	}
	hub.Publish(eventID, "round", "first")
	first := readWS(t, conn)
	if first.Type != "event" || first.Data != "first" {
		t.Fatalf("live frame = %+v", first)
	}
	_ = conn.Close()

	hub.Publish(eventID, "round", "missed")
	conn2 := dialWS(t, h, path+"&since="+strconv.FormatUint(first.Seq, 10), token)
	msg := readWS(t, conn2)
	if msg.Type != "event" || msg.Data != "missed" || msg.Seq <= first.Seq {
		t.Fatalf("replayed frame = %+v", msg)
	}
}

func TestWSStaleSinceFallsBackToSnapshot(t *testing.T) {
	_, _, hub, h, eventID, token := newWSEnv(t) // ring size 64
	for i := 0; i < 100; i++ {
		hub.Publish(eventID, "round", i)
	}
	path := "/api/ws?event_id=" + strconv.FormatInt(eventID, 10) + "&topics=round&since=1"
	conn := dialWS(t, h, path, token)
	if msg := readWS(t, conn); msg.Type != "snapshot" || msg.Topic != "round" {
		t.Fatalf("stale since frame = %+v", msg)
	}
}

func TestWSScreenToken(t *testing.T) {
	_, _, _, h, eventID, _ := newWSEnv(t)
	path := "/api/ws?event_id=" + strconv.FormatInt(eventID, 10) + "&topics=scoreboard&token=screen-ws"
	conn := dialWS(t, h, path, "")
	msg := readWS(t, conn)
	if msg.Type != "snapshot" || msg.Topic != "scoreboard" {
		t.Fatalf("screen frame = %+v", msg)
	}
}

func TestWSScreenTokenCanSubscribeGameboxes(t *testing.T) {
	_, _, _, h, eventID, _ := newWSEnv(t)
	path := "/api/ws?event_id=" + strconv.FormatInt(eventID, 10) + "&topics=gameboxes&token=screen-ws"
	conn := dialWS(t, h, path, "")
	if msg := readWS(t, conn); msg.Type != "snapshot" || msg.Topic != "gameboxes" {
		t.Fatalf("screen gameboxes frame = %+v", msg)
	}
}

func TestWSRejectsNoAuthAndBadTopic(t *testing.T) {
	_, _, _, h, eventID, token := newWSEnv(t)
	srv := httptest.NewServer(h)
	defer srv.Close()
	base := strings.Replace(srv.URL, "http", "ws", 1)
	noAuth := base + "/api/ws?event_id=" + strconv.FormatInt(eventID, 10) + "&topics=scoreboard"
	if _, resp, err := websocket.DefaultDialer.Dial(noAuth, nil); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no auth dial = %v status %v", err, resp)
	}
	header := http.Header{"Cookie": []string{sessionCookieName + "=" + token}}
	bad := base + "/api/ws?event_id=" + strconv.FormatInt(eventID, 10) + "&topics=secret"
	if _, resp, err := websocket.DefaultDialer.Dial(bad, header); err == nil || resp == nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad topic dial = %v status %v", err, resp)
	}
}

func dialWSStatus(t *testing.T, h http.Handler, path, cookie string) int {
	t.Helper()
	srv := httptest.NewServer(h)
	defer srv.Close()
	header := http.Header{}
	if cookie != "" {
		header.Set("Cookie", sessionCookieName+"="+cookie)
	}
	conn, resp, err := websocket.DefaultDialer.Dial(strings.Replace(srv.URL, "http", "ws", 1)+path, header)
	if err == nil {
		_ = conn.Close()
		t.Fatalf("dial %s unexpectedly succeeded", path)
	}
	if resp == nil {
		t.Fatalf("dial %s: no response (%v)", path, err)
	}
	return resp.StatusCode
}

func TestWSTeamGameboxesForbidden(t *testing.T) {
	pool, q, _, h, eventID, _ := newWSEnv(t)
	ctx := context.Background()
	var teamID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','inv-ws-team','approved') RETURNING id`,
		eventID).Scan(&teamID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	token, _, userID := newTestUserSession(t, pool, q, "blue", "user")
	if _, err := pool.Exec(ctx,
		`INSERT INTO team_members (team_id,user_id,event_id,role) VALUES ($1,$2,$3,'captain')`,
		teamID, userID, eventID); err != nil {
		t.Fatalf("insert member: %v", err)
	}
	path := "/api/ws?event_id=" + strconv.FormatInt(eventID, 10) + "&topics=gameboxes"
	if status := dialWSStatus(t, h, path, token); status != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", status)
	}
}

func TestWSDisabledAccountForbidden(t *testing.T) {
	pool, _, _, h, eventID, token := newWSEnv(t)
	if _, err := pool.Exec(context.Background(),
		`UPDATE users SET disabled = true WHERE username = 'root'`); err != nil {
		t.Fatalf("disable user: %v", err)
	}
	path := "/api/ws?event_id=" + strconv.FormatInt(eventID, 10) + "&topics=scoreboard"
	if status := dialWSStatus(t, h, path, token); status != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", status)
	}
}

func TestScreenTokenNoLeak(t *testing.T) {
	_, _, _, h, _, _ := newWSEnv(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/screen/screen-ws", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := strings.ToLower(rec.Body.String())
	for _, banned := range []string{"screen_token", "flag", "screen-ws"} {
		if strings.Contains(body, banned) {
			t.Fatalf("screen body contains %q: %s", banned, rec.Body.String())
		}
	}
}
