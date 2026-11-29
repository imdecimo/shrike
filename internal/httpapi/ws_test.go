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

func TestWSScreenToken(t *testing.T) {
	_, _, _, h, eventID, _ := newWSEnv(t)
	path := "/api/ws?event_id=" + strconv.FormatInt(eventID, 10) + "&topics=scoreboard&token=screen-ws"
	conn := dialWS(t, h, path, "")
	msg := readWS(t, conn)
	if msg.Type != "snapshot" || msg.Topic != "scoreboard" {
		t.Fatalf("screen frame = %+v", msg)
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
