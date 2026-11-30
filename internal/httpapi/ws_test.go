package httpapi

import (
	"context"
	"encoding/json"
	"errors"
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
	return newWSEnvWithCfg(t, config.Config{AppEnv: "development"})
}

func newWSEnvWithCfg(t *testing.T, cfg config.Config) (*pgxpool.Pool, *db.Queries, *realtime.Hub, http.Handler, int64, string) {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	hub := realtime.New(64, 8)
	h := New(Deps{Cfg: cfg, Pool: pool, Queries: q, Hub: hub})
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

func dialWSHeader(t *testing.T, srv *httptest.Server, path string, header http.Header) (*websocket.Conn, int) {
	t.Helper()
	conn, resp, err := websocket.DefaultDialer.Dial(strings.Replace(srv.URL, "http", "ws", 1)+path, header)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		return nil, status
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn, http.StatusSwitchingProtocols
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
	// Idle event state is reclaimed when the last subscriber leaves, so the
	// replay ring only survives while another subscriber keeps it alive. This
	// mirrors the multi-tab case: one tab stays open, the other reconnects.
	keeper := dialWS(t, h, path, token)
	if msg := readWS(t, keeper); msg.Type != "snapshot" {
		t.Fatalf("keeper frame = %+v", msg)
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

func TestWSConnectionCap(t *testing.T) {
	_, _, _, h, eventID, token := newWSEnv(t)
	path := "/api/ws?event_id=" + strconv.FormatInt(eventID, 10) + "&topics=round"
	conns := make([]*websocket.Conn, 0, 5)
	for i := 0; i < 5; i++ {
		conns = append(conns, dialWS(t, h, path, token))
	}
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()
	srv := httptest.NewServer(h)
	defer srv.Close()
	header := http.Header{"Cookie": []string{sessionCookieName + "=" + token}}
	_, resp, err := websocket.DefaultDialer.Dial(strings.Replace(srv.URL, "http", "ws", 1)+path, header)
	if err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("6th connection = %v status %v", err, resp)
	}
	// A foreign origin is rejected as 403 even while this key's cap is full.
	evil := http.Header{
		"Cookie": []string{sessionCookieName + "=" + token},
		"Origin": []string{"https://evil.example"},
	}
	if _, status := dialWSHeader(t, srv, path, evil); status != http.StatusForbidden {
		t.Fatalf("bad origin with a full cap = %d, want 403", status)
	}

	// Closing one connection must give the slot back to the same key.
	_ = conns[0].Close()
	deadline := time.Now().Add(2 * time.Second)
	for {
		conn, status := dialWSHeader(t, srv, path, header)
		if conn != nil {
			break
		}
		if status != http.StatusTooManyRequests || time.Now().After(deadline) {
			t.Fatalf("dial after releasing a slot = status %d, want a successful handshake", status)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestWSScreenConnectionCapIsPerIP(t *testing.T) {
	_, _, _, h, eventID, _ := newWSEnvWithCfg(t, config.Config{AppEnv: "development", TrustProxy: true})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	path := "/api/ws?event_id=" + strconv.FormatInt(eventID, 10) + "&topics=round&token=screen-ws"
	from := func(ip string) http.Header { return http.Header{"X-Forwarded-For": []string{ip}} }

	// A screen token is shared, so one display IP may open the per-IP budget and
	// no more; other display IPs keep their own budget.
	for i := 0; i < wsMaxScreenConnections; i++ {
		conn, status := dialWSHeader(t, srv, path, from("203.0.113.10"))
		if conn == nil {
			t.Fatalf("screen connection %d = status %d, want a successful handshake", i+1, status)
		}
	}
	if conn, status := dialWSHeader(t, srv, path, from("203.0.113.10")); conn != nil || status != http.StatusTooManyRequests {
		t.Fatalf("11th connection from one IP = %v status %d, want 429", conn, status)
	}
	conn, status := dialWSHeader(t, srv, path, from("203.0.113.11"))
	if conn == nil || status != http.StatusSwitchingProtocols {
		t.Fatalf("another IP = status %d, want a successful handshake", status)
	}
}

func TestWSRejectsBadOrigin(t *testing.T) {
	_, _, _, h, eventID, _ := newWSEnv(t)
	path := "/api/ws?event_id=" + strconv.FormatInt(eventID, 10) + "&topics=scoreboard&token=screen-ws"
	srv := httptest.NewServer(h)
	defer srv.Close()
	if _, status := dialWSHeader(t, srv, path, http.Header{"Origin": []string{"https://evil.example"}}); status != http.StatusForbidden {
		t.Fatalf("evil origin status = %d, want 403", status)
	}
	conn, status := dialWSHeader(t, srv, path, http.Header{"Origin": []string{srv.URL}})
	if conn == nil || status != http.StatusSwitchingProtocols {
		t.Fatalf("same origin status = %d, want a successful handshake", status)
	}
	if msg := readWS(t, conn); msg.Type != "snapshot" || msg.Topic != "scoreboard" {
		t.Fatalf("same origin frame = %+v", msg)
	}
}

func TestWSPublicBaseURLOrigin(t *testing.T) {
	_, _, _, h, eventID, _ := newWSEnvWithCfg(t, config.Config{AppEnv: "development", PublicBaseURL: "https://public.example"})
	path := "/api/ws?event_id=" + strconv.FormatInt(eventID, 10) + "&topics=scoreboard&token=screen-ws"
	srv := httptest.NewServer(h)
	defer srv.Close()
	conn, status := dialWSHeader(t, srv, path, http.Header{"Origin": []string{"https://public.example"}})
	if conn == nil || status != http.StatusSwitchingProtocols {
		t.Fatalf("public base url status = %d, want a successful handshake", status)
	}
	if msg := readWS(t, conn); msg.Type != "snapshot" || msg.Topic != "scoreboard" {
		t.Fatalf("public base url frame = %+v", msg)
	}
	if _, status := dialWSHeader(t, srv, path, http.Header{"Origin": []string{"https://other.example"}}); status != http.StatusForbidden {
		t.Fatalf("other origin status = %d, want 403", status)
	}
}

func TestWSSnapshotErrorFrame(t *testing.T) {
	_, _, hub, h, eventID, token := newWSEnv(t)
	hub.SetSnapshot(func(context.Context, int64, string) (any, error) {
		return nil, errors.New("boom: internal")
	})
	path := "/api/ws?event_id=" + strconv.FormatInt(eventID, 10) + "&topics=round"
	conn := dialWS(t, h, path, token)
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	if strings.Contains(string(raw), "boom") {
		t.Fatalf("frame leaked the internal error: %s", raw)
	}
	var msg wsMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("decode frame %s: %v", raw, err)
	}
	if msg.Type != "error" || msg.Topic != "round" || msg.Data != "snapshot_unavailable" {
		t.Fatalf("frame = %+v", msg)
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
