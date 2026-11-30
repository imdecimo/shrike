package httpapi

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"

	"github.com/decimo/shrike/internal/realtime"
	"github.com/decimo/shrike/internal/store/db"
)

var defaultTopics = []string{"scoreboard", "round", "submissions", "bulletins"}

type wsMessage struct {
	Type  string    `json:"type"`
	Topic string    `json:"topic"`
	Seq   uint64    `json:"seq"`
	Data  any       `json:"data"`
	At    time.Time `json:"at"`
}

const (
	wsMaxConnections       = 5
	wsMaxScreenConnections = 10
)

// CheckOrigin is permissive because the handshake's origin is validated by
// originAllowed before the upgrade.
var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 4096,
	CheckOrigin:     func(*http.Request) bool { return true },
}

func parseTopics(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return defaultTopics, nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		topic := strings.TrimSpace(part)
		if !realtime.ValidTopic(topic) {
			return nil, realtime.ErrInvalidTopic
		}
		out = append(out, topic)
	}
	return out, nil
}

func (h *Handlers) ws(w http.ResponseWriter, r *http.Request) {
	eventID, err := strconv.ParseInt(r.URL.Query().Get("event_id"), 10, 64)
	if err != nil || eventID <= 0 {
		writeError(w, http.StatusBadRequest, "bad_event_id", "赛事 ID 不合法")
		return
	}
	topics, err := parseTopics(r.URL.Query().Get("topics"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_topic", "主题不合法")
		return
	}
	since, _ := strconv.ParseUint(r.URL.Query().Get("since"), 10, 64)
	var key string
	limit := wsMaxConnections
	if token := r.URL.Query().Get("token"); token != "" {
		ev, err := h.q.GetEventByScreenToken(r.Context(), token)
		if err != nil || ev.ID != eventID {
			writeError(w, http.StatusUnauthorized, "bad_screen_token", "大屏凭证无效")
			return
		}
		// A screen token is shared by every display, so the budget is per
		// display IP rather than one global bucket that a single client could
		// exhaust for all viewers.
		key = "screen:" + token + ":" + strconv.FormatInt(eventID, 10) + ":" + h.clientIP(r)
		limit = wsMaxScreenConnections
	} else {
		su, ok := sessionFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized", "请先登录")
			return
		}
		if su.Disabled {
			writeError(w, http.StatusForbidden, "account_disabled", "账号已被禁用")
			return
		}
		role := h.eventRole(r.Context(), eventID, su.UserID, su.Role)
		if role == eventRoleNone {
			if _, err := h.q.GetTeamForUser(r.Context(), db.GetTeamForUserParams{EventID: eventID, UserID: su.UserID}); err != nil {
				writeError(w, http.StatusForbidden, "forbidden", "无权订阅该赛事")
				return
			}
		}
		if !staffRole(role) {
			topics = removeTopic(topics, "gameboxes")
			if len(topics) == 0 {
				writeError(w, http.StatusForbidden, "forbidden", "无权订阅该赛事")
				return
			}
		}
		key = "user:" + strconv.FormatInt(su.UserID, 10) + ":" + strconv.FormatInt(eventID, 10)
	}
	// Origin is checked before the connection cap so a foreign page is always
	// rejected as 403 — even when the caller's cap is already full — and cannot
	// probe another account's cap state.
	if !originAllowed(r, h.cfg.PublicBaseURL) {
		writeError(w, http.StatusForbidden, "bad_origin", "来源不被允许")
		return
	}
	if !h.wsConns.acquire(key, limit) {
		writeError(w, http.StatusTooManyRequests, "too_many_connections", "连接数已达上限")
		return
	}
	defer h.wsConns.release(key)
	if h.hub == nil {
		writeError(w, http.StatusServiceUnavailable, "realtime_unavailable", "实时服务不可用")
		return
	}
	sub, replay, needSnapshot, err := h.hub.Subscribe(r.Context(), eventID, topics, since)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_topic", "主题不合法")
		return
	}
	defer sub.Close()

	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	conn.SetReadLimit(1024)
	_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	conn.SetPongHandler(func(string) error {
		_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		return nil
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				_ = conn.Close()
				return
			}
		}
	}()

	write := func(msg wsMessage) error {
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		return conn.WriteJSON(msg)
	}
	if needSnapshot {
		// Seq is captured before reading the snapshots: an event published while
		// the snapshots are being read gets a larger seq, is delivered after them,
		// and client-side merges are idempotent (by id / full replace).
		snapshotSeq := h.hub.CurrentSeq(eventID)
		for _, topic := range topics {
			data, err := h.hub.Snapshot(r.Context(), eventID, topic)
			if err != nil {
				h.log.Warn("snapshot failed", "event_id", eventID, "topic", topic, "error", err)
				_ = write(wsMessage{Type: "error", Topic: topic, Data: "snapshot_unavailable", At: time.Now().UTC()})
				continue
			}
			if err := write(wsMessage{Type: "snapshot", Topic: topic, Seq: snapshotSeq, Data: data, At: time.Now().UTC()}); err != nil {
				return
			}
		}
	} else {
		for _, ev := range replay {
			if err := write(wsMessage{Type: "event", Topic: ev.Topic, Seq: ev.Seq, Data: ev.Data, At: ev.At}); err != nil {
				return
			}
		}
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case ev, ok := <-sub.Events():
			if !ok {
				return
			}
			if err := write(wsMessage{Type: "event", Topic: ev.Topic, Seq: ev.Seq, Data: ev.Data, At: ev.At}); err != nil {
				return
			}
		case <-ticker.C:
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err != nil {
				return
			}
		case <-done:
			return
		case <-r.Context().Done():
			return
		}
	}
}

func staffRole(role eventRole) bool {
	return role == eventRolePlatformRoot || role == eventRoleAdmin || role == eventRoleReferee
}

func removeTopic(topics []string, drop string) []string {
	out := make([]string, 0, len(topics))
	for _, t := range topics {
		if t != drop {
			out = append(out, t)
		}
	}
	return out
}

func (h *Handlers) screenEvent(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	ev, err := h.q.GetEventByScreenToken(r.Context(), token)
	if err != nil {
		writeError(w, http.StatusNotFound, "screen_not_found", "大屏凭证无效")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"event_id":               ev.ID,
		"name":                   ev.Name,
		"status":                 ev.Status,
		"round_duration_seconds": ev.RoundDurationSeconds,
		"topics":                 []string{"scoreboard", "gameboxes", "submissions", "bulletins", "round"},
	})
}
