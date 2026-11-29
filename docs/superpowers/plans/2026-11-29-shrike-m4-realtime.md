# Shrike M4 Realtime & Big Screen Implementation Plan (Plan 4A)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 实现 M4 的实时后端与大屏：事件级 WebSocket hub（主题、递增 seq、快照与断线补发）、公告 CRUD、运维总览、临时榜/实时榜数据，以及 `/screen?token=...` 大屏页面。

**Architecture:** 新增 `internal/realtime`：每赛事一个内存状态（seq + 环形缓冲 + 订阅者），`Publish` 由 round/gamebox/HTTP 触发；连接时按 `since` 补发或发送全量快照。HTTP 层新增 `/api/ws`、`/api/screen/:token`、公告、overview；大屏使用 React + 原生 WebSocket 客户端，断线按最后 seq 重连。选手端/管理端运维台拆到 Plan 4B。

**Tech Stack:** Go 1.23+、chi v5、pgx v5、sqlc、PostgreSQL 16、`github.com/gorilla/websocket v1.5.3`、React 19、TypeScript strict、TanStack Router/Query、Tailwind CSS 4、Vitest/Testing Library、原生 SVG 图表。

**Spec:** `docs/superpowers/specs/2026-11-28-shrike-design.md`

## Plan Series

| 计划 | 内容 |
|---|---|
| 已完成 M0–M2 | 基座、赛事配置、Docker 编排 |
| 已完成 M3 | 回合、Flag、Checker、计分、提交、快照 |
| **本计划 4A** | M4 实时后端、WebSocket、公告、overview、大屏 |
| 4B | M4 选手端完整 UI、管理端实时运维台 |
| 5 | M5–M6 反作弊、导出、压测、演练验收 |

## Global Constraints

- Go 1.23+；module `github.com/decimo/shrike`；数据库 PostgreSQL 16；前端 React 19 + TypeScript strict。
- WS 主题固定为 `scoreboard`、`gameboxes`、`submissions`、`bulletins`、`round`；每赛事 seq 从 1 递增，事件携带 `topic`/`seq`/`type`/`data`/`at`。
- 连接时 `since=0` 或早于环形缓冲最旧 `seq-1` 时，为每个主题发送全量 `snapshot`（含当前 seq）；否则只补发 `seq > since` 的事件。
- 鉴权：会话 Cookie 或赛事 `screen_token`；大屏 token 只读。匿名连接一律拒绝（公开观众通过大屏 token 观看）。`gameboxes` 主题仅 staff 或 screen token；其他主题允许该赛事的登录队伍/staff。
- 公告只有 `published_at IS NOT NULL AND published_at <= now()` 对公开端可见；草稿仅 staff。
- 任何 WS/公告/overview 响应不得包含 Flag 明文或其他队伍的 Flag。
- 单实例内存 hub，无 Redis；慢订阅者溢出时断开，由客户端重连补快照。
- 数据库测试 `TEST_DATABASE_URL` 未设置时 `t.Skip`；`go test -p 1 ./...`；前端 `pnpm -C web test`、`pnpm -C web build`。
- 一个任务一个 Conventional Commit。

## Review Focus

1. **断线补发边界**：`since` 正好等于当前 seq 时不重复；早于环形缓冲最旧 seq-1 时必须发快照；快照与后续事件不能丢 seq。测试在 Task 2/3/6。
2. **慢订阅者**：缓冲满时必须断开而不是阻塞 `Publish` 或静默丢事件；客户端重连后得到快照。测试在 Task 2。
3. **WS 鉴权与主题越权**：无会话/无 token、错误 token、队伍订阅 `gameboxes`、未知主题都必须被拒绝。测试在 Task 3/8。
4. **临时榜 split**：fixed 与 split 的 live attack 必须与结算规则一致（floor、余数给首个提交），不能重复计同一提交。测试在 Task 5。
5. **公告可见性**：草稿公告不出现在公开列表/大屏，publish 后立即通过 WS 广播。测试在 Task 4/7。
6. **大屏重连**：WS 断开后按最后 seq 重连；服务端要求快照时客户端清空累积状态，不重复叠加分数。测试在 Task 6/7。

---

### Task 1: M4 公告表、screen token 索引与查询

**Files:**
- Create: `internal/store/migrations/000005_bulletins.up.sql`
- Create: `internal/store/migrations/000005_bulletins.down.sql`
- Modify: `internal/store/schema.sql`
- Create: `internal/store/queries/bulletins.sql`
- Modify: `internal/store/queries/events.sql`
- Modify: `internal/store/queries/gameboxes.sql`
- Modify: `internal/store/queries/check_results.sql`
- Modify: `internal/store/queries/flag_submissions.sql`
- Generate: `internal/store/db/*.sql.go`
- Modify: `internal/store/storetest/db.go`
- Test: `internal/store/m4_migrate_test.go`

**Interfaces:**
- Consumes: 现有 events/gameboxes/check_results/flag_submissions。
- Produces: 表 `bulletins`；查询 `CreateBulletin`、`GetBulletin`、`ListBulletinsByEvent`、`ListPublishedBulletins`、`UpdateBulletin`、`PublishBulletin`、`DeleteBulletin`、`GetEventByScreenToken`、`CountGameboxesByStatus`、`CountChecksByStatusForRound`、`ListValidSubmissionsWithTarget`、`CountSubmissionsSince`、`ListRecentSubmissions`。

- [ ] **Step 1: 写迁移失败测试**

`internal/store/m4_migrate_test.go`：

```go
package store_test

import (
	"context"
	"testing"

	"github.com/decimo/shrike/internal/store/storetest"
)

func TestM4BulletinsAndScreenIndex(t *testing.T) {
	pool := storetest.NewDB(t)
	ctx := context.Background()
	var exists bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema='public' AND table_name='bulletins')`).
		Scan(&exists); err != nil || !exists {
		t.Fatalf("bulletins table missing: %v", err)
	}
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token) VALUES ('m4','screen-4') RETURNING id`).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	var severity string
	var published bool
	if err := pool.QueryRow(ctx,
		`INSERT INTO bulletins (event_id,title,body,severity)
		 VALUES ($1,'公告','内容','info') RETURNING severity, published_at IS NOT NULL`,
		eventID).Scan(&severity, &published); err != nil {
		t.Fatalf("insert bulletin: %v", err)
	}
	if severity != "info" || published {
		t.Fatalf("bulletin defaults = %s/%v", severity, published)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO bulletins (event_id,title,body,severity) VALUES ($1,'x','y','bogus')`,
		eventID); err == nil {
		t.Fatalf("invalid severity should violate CHECK")
	}
	var idx bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE schemaname='public' AND indexname='events_screen_token_idx')`).
		Scan(&idx); err != nil || !idx {
		t.Fatalf("events_screen_token_idx missing: %v", err)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/store -run TestM4Bulletins -v
```

Expected: FAIL（`bulletins table missing`）。

- [ ] **Step 3: 写迁移**

`internal/store/migrations/000005_bulletins.up.sql`：

```sql
CREATE TABLE bulletins (
    id           BIGSERIAL PRIMARY KEY,
    event_id     BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    title        TEXT NOT NULL,
    body         TEXT NOT NULL,
    severity     TEXT NOT NULL DEFAULT 'info'
        CHECK (severity IN ('info','warning','critical')),
    published_at TIMESTAMPTZ,
    created_by   BIGINT REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX bulletins_event_published_idx ON bulletins (event_id, published_at DESC);
CREATE UNIQUE INDEX events_screen_token_idx ON events (screen_token);
```

`internal/store/migrations/000005_bulletins.down.sql`：

```sql
DROP INDEX IF EXISTS events_screen_token_idx;
DROP TABLE IF EXISTS bulletins;
```

- [ ] **Step 4: 同步 schema.sql 与清表列表**

在 `internal/store/schema.sql` 末尾追加与 up 迁移相同的 `bulletins` 表（索引不写）。

`internal/store/storetest/db.go` 的 truncate 列表加入 `bulletins`（放在 `events` 之前）：

```go
		`TRUNCATE bulletins, score_adjustments, score_snapshots, flag_submissions, check_results, rounds,
		         jobs, port_allocations, gameboxes, event_staff, team_members, targets, teams, events,
		         sessions, audit_logs, users, settings RESTART IDENTITY CASCADE;
```

- [ ] **Step 5: 新增查询**

`internal/store/queries/bulletins.sql`：

```sql
-- name: CreateBulletin :one
INSERT INTO bulletins (event_id,title,body,severity,published_at,created_by)
VALUES ($1,$2,$3,$4,$5,$6) RETURNING *;

-- name: GetBulletin :one
SELECT * FROM bulletins WHERE id=$1;

-- name: ListBulletinsByEvent :many
SELECT * FROM bulletins WHERE event_id=$1 ORDER BY created_at DESC;

-- name: ListPublishedBulletins :many
SELECT * FROM bulletins
WHERE event_id=$1 AND published_at IS NOT NULL AND published_at <= now()
ORDER BY published_at DESC
LIMIT 50;

-- name: UpdateBulletin :exec
UPDATE bulletins SET title=$2, body=$3, severity=$4, updated_at=now() WHERE id=$1;

-- name: PublishBulletin :execrows
UPDATE bulletins SET published_at=now(), updated_at=now()
WHERE id=$1 AND published_at IS NULL;

-- name: DeleteBulletin :exec
DELETE FROM bulletins WHERE id=$1;
```

`internal/store/queries/events.sql` 追加：

```sql
-- name: GetEventByScreenToken :one
SELECT * FROM events WHERE screen_token=$1;
```

`internal/store/queries/gameboxes.sql` 追加：

```sql
-- name: CountGameboxesByStatus :many
SELECT status, count(*)::int AS count FROM gameboxes WHERE event_id=$1 GROUP BY status;
```

`internal/store/queries/check_results.sql` 追加：

```sql
-- name: CountChecksByStatusForRound :many
SELECT status, count(*)::int AS count FROM check_results WHERE round_id=$1 GROUP BY status;
```

`internal/store/queries/flag_submissions.sql` 追加：

```sql
-- name: ListValidSubmissionsWithTarget :many
SELECT s.*, g.target_id, tg.name AS target_name, tg.attack_points
FROM flag_submissions s
JOIN gameboxes g ON g.id=s.victim_gamebox_id
JOIN targets tg ON tg.id=g.target_id
WHERE s.round_id=$1 AND s.is_valid
ORDER BY s.created_at, s.id;

-- name: CountSubmissionsSince :one
SELECT count(*) FROM flag_submissions
WHERE event_id=$1 AND is_valid AND created_at >= $2;

-- name: ListRecentSubmissions :many
SELECT s.id, s.round_id, r.seq AS round_seq, s.submitter_team_id,
       t.name AS submitter_team_name, vt.name AS victim_team_name,
       g.target_id, tg.name AS target_name, s.points, s.created_at
FROM flag_submissions s
JOIN rounds r ON r.id=s.round_id
JOIN teams t ON t.id=s.submitter_team_id
JOIN gameboxes g ON g.id=s.victim_gamebox_id
JOIN teams vt ON vt.id=g.team_id
JOIN targets tg ON tg.id=g.target_id
WHERE s.event_id=$1 AND s.is_valid
ORDER BY s.created_at DESC
LIMIT 50;
```

- [ ] **Step 6: 生成并运行测试**

Run:

```bash
make generate
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/store -run TestM4 -v
go build ./...
```

Expected: PASS。

- [ ] **Step 7: 提交**

```bash
git add internal/store
git commit -m "feat: add M4 bulletins and realtime queries"
```

---

### Task 2: 事件级实时 Hub

**Files:**
- Create: `internal/realtime/hub.go`
- Test: `internal/realtime/hub_test.go`

**Interfaces:**
- Consumes: 无（纯内存）。
- Produces:
  - `realtime.Event{Topic string; Seq uint64; Type string; Data any; At time.Time}`
  - `realtime.SnapshotFunc`：`func(ctx, eventID int64, topic string) (any, error)`
  - `realtime.New(ringSize, buffer int) *Hub`、`(*Hub).SetSnapshot`、`(*Hub).Publish`、`(*Hub).Subscribe`、`(*Hub).CurrentSeq`、`(*Hub).Snapshot`
  - `realtime.Subscriber`：`Events() <-chan Event`、`Close()`

- [ ] **Step 1: 写 Hub 测试**

`internal/realtime/hub_test.go`：

```go
package realtime

import (
	"context"
	"testing"
	"time"
)

func TestHubSeqReplayAndSnapshot(t *testing.T) {
	h := New(3, 4)
	h.Publish(1, "scoreboard", "a")
	h.Publish(1, "scoreboard", "b")
	h.Publish(1, "scoreboard", "c")
	h.Publish(1, "scoreboard", "d") // ring holds b,c,d

	sub, replay, needSnapshot, err := h.Subscribe(context.Background(), 1, []string{"scoreboard"}, 1)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()
	if needSnapshot {
		t.Fatalf("since=1 with ring b..d should not need snapshot")
	}
	if len(replay) != 3 || replay[0].Seq != 2 || replay[2].Seq != 4 {
		t.Fatalf("replay = %+v", replay)
	}

	if sub2, _, needSnapshot, _ := h.Subscribe(context.Background(), 1, []string{"scoreboard"}, 0); !needSnapshot {
		t.Fatalf("since=0 should need snapshot")
	} else {
		sub2.Close()
	}
	// Ring now holds 3,4,5: since=1 needs event 2, which has been evicted.
	h.Publish(1, "scoreboard", "e")
	if sub3, _, needSnapshot, _ := h.Subscribe(context.Background(), 1, []string{"scoreboard"}, 1); !needSnapshot {
		t.Fatalf("since older than ring should need snapshot")
	} else {
		sub3.Close()
	}
}

func TestHubFiltersTopicsAndDelivers(t *testing.T) {
	h := New(16, 4)
	sub, _, _, err := h.Subscribe(context.Background(), 1, []string{"round"}, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()
	h.Publish(1, "scoreboard", "ignored")
	h.Publish(1, "round", "round-1")
	select {
	case ev := <-sub.Events():
		if ev.Topic != "round" || ev.Data != "round-1" {
			t.Fatalf("event = %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatalf("round event not delivered")
	}
}

func TestHubSlowSubscriberIsClosed(t *testing.T) {
	h := New(16, 1)
	sub, _, _, _ := h.Subscribe(context.Background(), 1, []string{"scoreboard"}, 0)
	defer sub.Close()
	h.Publish(1, "scoreboard", 1)
	h.Publish(1, "scoreboard", 2) // buffer full -> close
	deadline := time.After(time.Second)
	for {
		select {
		case _, ok := <-sub.Events():
			if !ok {
				return
			}
		case <-deadline:
			t.Fatalf("slow subscriber was not closed")
		}
	}
}

func TestHubSnapshot(t *testing.T) {
	h := New(4, 4)
	h.SetSnapshot(func(_ context.Context, eventID int64, topic string) (any, error) {
		return map[string]any{"event_id": eventID, "topic": topic}, nil
	})
	v, err := h.Snapshot(context.Background(), 7, "round")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if v.(map[string]any)["event_id"] != int64(7) {
		t.Fatalf("snapshot = %+v", v)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
go test ./internal/realtime -v
```

Expected: FAIL（`undefined: New`）。

- [ ] **Step 3: 实现 Hub**

`internal/realtime/hub.go`：

```go
package realtime

import (
	"context"
	"errors"
	"sync"
	"time"
)

var ErrInvalidTopic = errors.New("realtime: 未知主题")

var topics = map[string]bool{
	"scoreboard": true, "gameboxes": true, "submissions": true,
	"bulletins": true, "round": true,
}

func ValidTopic(topic string) bool { return topics[topic] }

type Event struct {
	Topic string    `json:"topic"`
	Seq   uint64    `json:"seq"`
	Type  string    `json:"type"`
	Data  any       `json:"data"`
	At    time.Time `json:"at"`
}

type SnapshotFunc func(ctx context.Context, eventID int64, topic string) (any, error)

type Hub struct {
	mu       sync.Mutex
	states   map[int64]*state
	snapshot SnapshotFunc
	ringSize int
	buffer   int
}

type state struct {
	seq  uint64
	ring []Event
	subs map[*Subscriber]struct{}
}

type Subscriber struct {
	hub      *Hub
	eventID  int64
	topics   map[string]bool
	ch       chan Event
	closeOnce sync.Once
}

func New(ringSize, buffer int) *Hub {
	if ringSize <= 0 {
		ringSize = 512
	}
	if buffer <= 0 {
		buffer = 64
	}
	return &Hub{states: map[int64]*state{}, ringSize: ringSize, buffer: buffer}
}

func (h *Hub) SetSnapshot(fn SnapshotFunc) {
	h.mu.Lock()
	h.snapshot = fn
	h.mu.Unlock()
}

func (h *Hub) stateLocked(eventID int64) *state {
	st := h.states[eventID]
	if st == nil {
		st = &state{subs: map[*Subscriber]struct{}{}}
		h.states[eventID] = st
	}
	return st
}

func (h *Hub) Publish(eventID int64, topic string, data any) {
	if !ValidTopic(topic) {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.stateLocked(eventID)
	st.seq++
	ev := Event{Topic: topic, Seq: st.seq, Type: "event", Data: data, At: time.Now().UTC()}
	st.ring = append(st.ring, ev)
	if len(st.ring) > h.ringSize {
		st.ring = append([]Event(nil), st.ring[len(st.ring)-h.ringSize:]...)
	}
	for sub := range st.subs {
		if !sub.topics[topic] {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
			delete(st.subs, sub)
			sub.closeOnce.Do(func() { close(sub.ch) })
		}
	}
}

func (h *Hub) Subscribe(ctx context.Context, eventID int64, requested []string, since uint64) (*Subscriber, []Event, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, false, err
	}
	if len(requested) == 0 {
		return nil, nil, false, ErrInvalidTopic
	}
	topicSet := make(map[string]bool, len(requested))
	for _, topic := range requested {
		if !ValidTopic(topic) {
			return nil, nil, false, ErrInvalidTopic
		}
		topicSet[topic] = true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.stateLocked(eventID)
	needSnapshot := since == 0 || len(st.ring) == 0 || since+1 < st.ring[0].Seq
	var replay []Event
	if !needSnapshot {
		for _, ev := range st.ring {
			if ev.Seq > since && topicSet[ev.Topic] {
				replay = append(replay, ev)
			}
		}
	}
	sub := &Subscriber{hub: h, eventID: eventID, topics: topicSet, ch: make(chan Event, h.buffer)}
	st.subs[sub] = struct{}{}
	return sub, replay, needSnapshot, nil
}

func (h *Hub) CurrentSeq(eventID int64) uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if st := h.states[eventID]; st != nil {
		return st.seq
	}
	return 0
}

func (h *Hub) Snapshot(ctx context.Context, eventID int64, topic string) (any, error) {
	if !ValidTopic(topic) {
		return nil, ErrInvalidTopic
	}
	h.mu.Lock()
	fn := h.snapshot
	h.mu.Unlock()
	if fn == nil {
		return nil, errors.New("realtime: snapshot provider 未配置")
	}
	return fn(ctx, eventID, topic)
}

func (s *Subscriber) Events() <-chan Event { return s.ch }

func (s *Subscriber) Close() {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	if st := s.hub.states[s.eventID]; st != nil {
		delete(st.subs, s)
	}
	s.closeOnce.Do(func() { close(s.ch) })
}
```

- [ ] **Step 4: 运行测试确认通过**

Run:

```bash
go test ./internal/realtime -v
```

Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/realtime
git commit -m "feat: add per-event realtime hub"
```

---

### Task 3: WebSocket、screen token 与快照

**Files:**
- Create: `internal/httpapi/ws.go`
- Create: `internal/realtime/payloads.go`
- Test: `internal/httpapi/ws_test.go`
- Modify: `internal/httpapi/handlers.go`
- Modify: `internal/httpapi/router.go`
- Modify: `go.mod` / `go.sum`

**Interfaces:**
- Consumes: `realtime.Hub`、`db.GetEventByScreenToken`、`eventRole`/`GetTeamForUser`、`newTestUserSession`。
- Produces:
  - `GET /api/ws?event_id=&topics=&since=&token=`
  - `GET /api/screen/:token`
  - `httpapi.Deps.Hub *realtime.Hub`、`Handlers.hub`
  - 帧 `wsMessage{Type,Topic,Seq,Data,At}`
  - `realtime.Scoreboard`/`Gameboxes`/`Submissions`/`Bulletins`/`Round` 五个主题负载（Task 4–7 共用）

- [ ] **Step 1: 加依赖并写 WS 测试**

Run:

```bash
go get github.com/gorilla/websocket@v1.5.3
go mod tidy
```

`internal/httpapi/ws_test.go`：

```go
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
```

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run TestWS -v
```

Expected: FAIL（`Deps.Hub`/`wsMessage` 未定义）。

- [ ] **Step 3: 实现 WS 与 screen API**

`internal/httpapi/ws.go`：

```go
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

var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 4096,
	CheckOrigin: func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		if origin == "" {
			return true
		}
		u, err := url.Parse(origin)
		return err == nil && u.Host == r.Host
	},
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
	screen := false
	if token := r.URL.Query().Get("token"); token != "" {
		ev, err := h.q.GetEventByScreenToken(r.Context(), token)
		if err != nil || ev.ID != eventID {
			writeError(w, http.StatusUnauthorized, "bad_screen_token", "大屏凭证无效")
			return
		}
		screen = true
	} else {
		su, ok := sessionFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized", "请先登录")
			return
		}
		role := h.eventRole(r.Context(), eventID, su.UserID, su.Role)
		if role == eventRoleNone {
			if _, err := h.q.GetTeamForUser(r.Context(), db.GetTeamForUserParams{EventID: eventID, UserID: su.UserID}); err != nil {
				writeError(w, http.StatusForbidden, "forbidden", "无权订阅该赛事")
				return
			}
		}
		if !screen && !staffRole(role) {
			topics = removeTopic(topics, "gameboxes")
			if len(topics) == 0 {
				writeError(w, http.StatusForbidden, "forbidden", "无权订阅该赛事")
				return
			}
		}
	}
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
	defer conn.Close()
	conn.SetReadLimit(1024)
	_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	conn.SetPongHandler(func(string) error {
		_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		return nil
	})
	go func() {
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
				_ = write(wsMessage{Type: "error", Topic: topic, Data: err.Error(), At: time.Now().UTC()})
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
			_ = conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second))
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
		"event_id": ev.ID,
		"name":     ev.Name,
		"status":   ev.Status,
		"round_duration_seconds": ev.RoundDurationSeconds,
		"topics":   []string{"scoreboard", "gameboxes", "submissions", "bulletins", "round"},
	})
}
```

- [ ] **Step 4: 负载类型、Deps 与快照**

`internal/realtime/payloads.go`（五个主题的唯一负载定义；事件与快照共用）：

```go
package realtime

import "time"

// 帧负载约定：snapshot 是全量替换（缺省字段视为空），event 是局部更新
// （缺省字段表示该部分不变）。Seq 是事件级全局序号，客户端据此丢弃重复帧。

type ScoreRow struct {
	TeamID   int64  `json:"team_id"`
	TeamName string `json:"team_name"`
	Attack   int32  `json:"live_attack"`
	Total    int32  `json:"live_total"`
	Rank     int32  `json:"rank"`
}

type ScorePoint struct {
	RoundSeq int32 `json:"round_seq"`
	TeamID   int64 `json:"team_id"`
	Total    int32 `json:"cumulative_total"`
}

type Scoreboard struct {
	RoundSeq int32        `json:"round_seq"`
	Mode     string       `json:"mode"`
	Scores   []ScoreRow   `json:"scores"`
	History  []ScorePoint `json:"history,omitempty"`
}

type GameboxState struct {
	ID         int64  `json:"id"`
	TeamID     int64  `json:"team_id"`
	TeamName   string `json:"team_name"`
	TargetID   int64  `json:"target_id"`
	TargetName string `json:"target_name"`
	Status     string `json:"status"`
}

type CheckState struct {
	GameboxID int64     `json:"gamebox_id"`
	Status    string    `json:"status"`
	CheckedAt time.Time `json:"checked_at"`
}

type Gameboxes struct {
	Gameboxes []GameboxState `json:"gameboxes,omitempty"`
	Checks    []CheckState   `json:"checks,omitempty"`
}

type Submission struct {
	ID                int64     `json:"id"`
	RoundSeq          int32     `json:"round_seq"`
	SubmitterTeamID   int64     `json:"submitter_team_id"`
	SubmitterTeamName string    `json:"submitter_team_name"`
	VictimTeamName    string    `json:"victim_team_name"`
	TargetName        string    `json:"target_name"`
	Points            int32     `json:"points"`
	CreatedAt         time.Time `json:"created_at"`
}

type Submissions struct {
	Submissions []Submission `json:"submissions,omitempty"`
}

type Bulletin struct {
	ID          int64     `json:"id"`
	Title       string    `json:"title"`
	Body        string    `json:"body"`
	Severity    string    `json:"severity"`
	PublishedAt time.Time `json:"published_at"`
}

type Bulletins struct {
	Bulletins []Bulletin `json:"bulletins,omitempty"`
	DeletedID int64      `json:"deleted_id,omitempty"`
}

type RoundInfo struct {
	ID        int64      `json:"id"`
	Seq       int32      `json:"seq"`
	Status    string     `json:"status"`
	StartedAt *time.Time `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at"`
	PausedAt  *time.Time `json:"paused_at"`
}

type Round struct {
	EventStatus string     `json:"event_status"`
	Round       *RoundInfo `json:"round"`
}
```

`Deps` 增加 `Hub *realtime.Hub`；`Handlers` 增加 `hub *realtime.Hub`；`newHandlers` 设置 `hub: deps.Hub`。`New` 在构造后：

```go
	if deps.Hub != nil {
		deps.Hub.SetSnapshot(h.snapshot)
	}
```

`internal/httpapi/handlers.go` 追加 snapshot 方法：

```go
func (h *Handlers) snapshot(ctx context.Context, eventID int64, topic string) (any, error) {
	switch topic {
	case "scoreboard":
		return h.scoreboardSnapshot(ctx, eventID)
	case "round":
		return h.roundSnapshot(ctx, eventID)
	case "gameboxes":
		return h.gameboxesSnapshot(ctx, eventID)
	case "submissions":
		return h.submissionsSnapshot(ctx, eventID)
	case "bulletins":
		return h.bulletinsSnapshot(ctx, eventID)
	default:
		return nil, realtime.ErrInvalidTopic
	}
}

func (h *Handlers) roundSnapshot(ctx context.Context, eventID int64) (realtime.Round, error) {
	ev, err := h.q.GetEvent(ctx, eventID)
	if err != nil {
		return realtime.Round{}, err
	}
	out := realtime.Round{EventStatus: ev.Status}
	row, err := h.q.GetLatestRound(ctx, eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return realtime.Round{}, err
	}
	if row.Status == "running" || row.Status == "settling" {
		out.Round = roundInfoFromRow(row)
	}
	return out, nil
}

func roundInfoFromRow(row db.Round) *realtime.RoundInfo {
	return &realtime.RoundInfo{
		ID: row.ID, Seq: row.Seq, Status: row.Status,
		StartedAt: timePtr(row.StartedAt), EndedAt: timePtr(row.EndedAt), PausedAt: timePtr(row.PausedAt),
	}
}
```

Task 3 先提供其余快照的最简实现（Task 4/5 只替换函数体，不改签名）：

```go
func (h *Handlers) scoreboardSnapshot(ctx context.Context, eventID int64) (realtime.Scoreboard, error) {
	rows, err := h.q.ListLatestSnapshots(ctx, eventID)
	if err != nil {
		return realtime.Scoreboard{}, err
	}
	out := realtime.Scoreboard{Scores: []realtime.ScoreRow{}}
	for _, row := range rows {
		out.Scores = append(out.Scores, realtime.ScoreRow{
			TeamID: row.TeamID, TeamName: row.TeamName,
			Attack: row.AttackPoints, Total: row.CumulativeTotal, Rank: row.Rank,
		})
	}
	sort.Slice(out.Scores, func(i, j int) bool {
		if out.Scores[i].Total != out.Scores[j].Total {
			return out.Scores[i].Total > out.Scores[j].Total
		}
		return out.Scores[i].TeamID < out.Scores[j].TeamID
	})
	for i := range out.Scores {
		out.Scores[i].Rank = int32(i + 1)
	}
	return out, nil
}

func (h *Handlers) gameboxesSnapshot(ctx context.Context, eventID int64) (realtime.Gameboxes, error) {
	out := realtime.Gameboxes{Gameboxes: []realtime.GameboxState{}}
	if h.gameboxes == nil {
		return out, nil
	}
	views, err := h.gameboxes.List(ctx, eventID)
	if err != nil {
		return out, err
	}
	for _, v := range views {
		out.Gameboxes = append(out.Gameboxes, realtime.GameboxState{
			ID: v.ID, TeamID: v.TeamID, TeamName: v.TeamName,
			TargetID: v.TargetID, TargetName: v.TargetName, Status: v.Status,
		})
	}
	return out, nil
}

func (h *Handlers) submissionsSnapshot(ctx context.Context, eventID int64) (realtime.Submissions, error) {
	rows, err := h.q.ListRecentSubmissions(ctx, eventID)
	if err != nil {
		return realtime.Submissions{}, err
	}
	out := realtime.Submissions{Submissions: make([]realtime.Submission, 0, len(rows))}
	for _, row := range rows {
		out.Submissions = append(out.Submissions, realtime.Submission{
			ID: row.ID, RoundSeq: row.RoundSeq,
			SubmitterTeamID: row.SubmitterTeamID, SubmitterTeamName: row.SubmitterTeamName,
			VictimTeamName: row.VictimTeamName, TargetName: row.TargetName,
			Points: row.Points, CreatedAt: row.CreatedAt.Time,
		})
	}
	return out, nil
}

func (h *Handlers) bulletinsSnapshot(ctx context.Context, eventID int64) (realtime.Bulletins, error) {
	rows, err := h.q.ListPublishedBulletins(ctx, eventID)
	if err != nil {
		return realtime.Bulletins{}, err
	}
	out := realtime.Bulletins{Bulletins: make([]realtime.Bulletin, 0, len(rows))}
	for _, row := range rows {
		out.Bulletins = append(out.Bulletins, bulletinFromRow(row))
	}
	return out, nil
}
```

`bulletinFromRow` 在 Task 4 定义；Task 3 先给出：

```go
func bulletinFromRow(row db.Bulletin) realtime.Bulletin {
	return realtime.Bulletin{
		ID: row.ID, Title: row.Title, Body: row.Body, Severity: row.Severity,
		PublishedAt: row.PublishedAt.Time,
	}
}
```

`handlers.go` 需要补 imports：`errors`、`sort`、`time`、`github.com/jackc/pgx/v5`、`internal/realtime`。

- [ ] **Step 5: 路由与测试**

`router.go` `/api` 组内：

```go
		r.Get("/ws", h.ws)
		r.Get("/screen/{token}", h.screenEvent)
```

`withRequestTimeouts` 必须放行 WebSocket，否则 `middleware.Timeout(30s)` 会在 30 秒后取消请求上下文、断开每个大屏连接：

```go
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// WebSocket 连接的生命周期由客户端和 ping/pong 管理，不能套请求超时。
		if r.URL.Path == "/api/ws" {
			next.ServeHTTP(w, r)
			return
		}
		if isLongRunningAPI(r.URL.Path) {
			long.ServeHTTP(w, r)
			return
		}
		fast.ServeHTTP(w, r)
	})
```

`ws.go` 的 imports 增加 `net/url`；`strings` 仍用于 `parseTopics`。

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run TestWS -v
```

Expected: PASS。

- [ ] **Step 6: 提交**

```bash
git add go.mod go.sum internal/httpapi internal/realtime
git commit -m "feat: add websocket and screen token APIs"
```

---

### Task 4: 发布器、公告 API 与事件发布

**Files:**
- Create: `internal/realtime/publish.go`
- Test: `internal/realtime/publish_test.go`
- Modify: `internal/round/engine.go` / `internal/round/check.go` / `internal/round/settle.go`
- Modify: `internal/gamebox/service.go`
- Modify: `internal/submission/service.go`
- Modify: `internal/store/queries/flag_submissions.sql`
- Create: `internal/httpapi/bulletins.go`
- Test: `internal/httpapi/bulletins_test.go`
- Modify: `internal/httpapi/handlers.go`（提交/公告行映射与发布 helper）
- Modify: `internal/httpapi/player.go`
- Modify: `internal/httpapi/event_admin.go`
- Modify: `internal/httpapi/router.go`
- Modify: `cmd/server/main.go`

**Interfaces:**
- Produces:
  - `realtime.NewPublisher(hub *Hub) *Publisher`、`(*Publisher).Publish(eventID int64, topic string, data any)`（nil-safe）
  - `GET /api/events/:id/bulletins`（仅已发布）
  - `GET/POST /api/admin/events/:id/bulletins`
  - `PATCH/DELETE /api/admin/events/:id/bulletins/:bulletinID`
  - `POST /api/admin/events/:id/bulletins/:bulletinID/publish`
  - `submission.Result.SubmissionID`
- 发布点：`round`（回合开始/暂停/恢复/结束/结算）、`scoreboard`（提交成功、结算）、`submissions`（提交成功）、`gameboxes`（状态变化、check 结果）、`bulletins`（创建即发布/发布/更新/删除）。

- [ ] **Step 1: 写发布器与测试**

`internal/realtime/publish.go`：

```go
package realtime

// Publisher is a nil-safe facade for services that hold an optional hub.
// A nil *Publisher is valid and drops events.
type Publisher struct {
	hub *Hub
}

func NewPublisher(hub *Hub) *Publisher { return &Publisher{hub: hub} }

func (p *Publisher) Publish(eventID int64, topic string, data any) {
	if p == nil || p.hub == nil || eventID <= 0 || !ValidTopic(topic) {
		return
	}
	p.hub.Publish(eventID, topic, data)
}
```

`internal/realtime/publish_test.go`：

```go
package realtime

import (
	"context"
	"testing"
	"time"
)

func TestPublisherIsNilSafeAndForwards(t *testing.T) {
	var nilPub *Publisher
	nilPub.Publish(1, "round", "ignored")

	h := New(8, 4)
	sub, _, _, err := h.Subscribe(context.Background(), 1, []string{"round"}, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()
	pub := NewPublisher(h)
	pub.Publish(1, "round", "started")
	pub.Publish(1, "bogus", "dropped")
	select {
	case ev := <-sub.Events():
		if ev.Topic != "round" || ev.Data != "started" {
			t.Fatalf("event = %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatalf("publisher did not forward")
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

```bash
go test ./internal/realtime -run TestPublisher -v
```

Expected: FAIL（`undefined: NewPublisher`）。

- [ ] **Step 3: 注入发布器并发布回合/检查事件**

`round.Config` 增加 `Publisher *realtime.Publisher`，`Engine` 增加 `pub *realtime.Publisher`，`New` 设置 `pub: cfg.Publisher`。

`internal/round/engine.go` 在 `HandleStartJob` 末尾 `e.audit(... "round.started" ...)` 之后：

```go
	e.publishRound(ctx, p.EventID)
```

新增 helper：

```go
func roundTimePtr(v pgtype.Timestamptz) *time.Time {
	if !v.Valid {
		return nil
	}
	t := v.Time
	return &t
}

// publishRound sends the current round state. A settle or pause can race the
// read, so the caller re-reads instead of trusting an older row.
func (e *Engine) publishRound(ctx context.Context, eventID int64) {
	if e.pub == nil {
		return
	}
	ev, err := e.q.GetEvent(ctx, eventID)
	if err != nil {
		return
	}
	var info *realtime.RoundInfo
	row, err := e.q.GetLatestRound(ctx, eventID)
	if err == nil && (row.Status == "running" || row.Status == "settling") {
		info = &realtime.RoundInfo{
			ID: row.ID, Seq: row.Seq, Status: row.Status,
			StartedAt: roundTimePtr(row.StartedAt), EndedAt: roundTimePtr(row.EndedAt),
			PausedAt: roundTimePtr(row.PausedAt),
		}
	}
	e.pub.Publish(eventID, "round", realtime.Round{EventStatus: ev.Status, Round: info})
}
```

`internal/round/check.go` 的 `recordCheck` 在插入成功后发布一次（每个 attempt 都发，屏幕能看到 down → ok 的恢复）：

```go
	if _, err := e.q.InsertCheckResult(ctx, db.InsertCheckResultParams{
		RoundID: p.RoundID, GameboxID: p.GameboxID,
		Status: string(result.Status), Message: truncateMessage(result.Message),
		LatencyMs: int32(result.LatencyMS), Attempt: int32(attempt),
	}); err != nil {
		return fmt.Errorf("记录检查结果失败: %w", err)
	}
	e.pub.Publish(p.EventID, "gameboxes", realtime.Gameboxes{
		Checks: []realtime.CheckState{{
			GameboxID: p.GameboxID, Status: string(result.Status), CheckedAt: time.Now().UTC(),
		}},
	})
	return nil
```

`internal/round/settle.go` 在 `persistSnapshots` 成功、`scheduleNextRound` 之前：

```go
	e.publishRound(ctx, p.EventID)
	e.publishScoreboard(ctx, ev, roundRow)
```

```go
func (e *Engine) publishScoreboard(ctx context.Context, ev db.Event, roundRow db.Round) {
	if e.pub == nil {
		return
	}
	rules, err := event.ParseRules(ev.Rules)
	if err != nil {
		rules = event.DefaultRules()
	}
	rows, err := e.q.ListLatestSnapshots(ctx, ev.ID)
	if err != nil {
		return
	}
	out := realtime.Scoreboard{RoundSeq: roundRow.Seq, Mode: rules.AttackMode, Scores: []realtime.ScoreRow{}}
	for _, row := range rows {
		out.Scores = append(out.Scores, realtime.ScoreRow{
			TeamID: row.TeamID, TeamName: row.TeamName,
			Attack: row.AttackPoints, Total: row.CumulativeTotal, Rank: row.Rank,
		})
	}
	e.pub.Publish(ev.ID, "scoreboard", out)
}
```

`gamebox.ServiceConfig` 增加 `Publisher *realtime.Publisher`，`Service` 增加 `pub`，`NewService` 设置 `pub: cfg.Publisher`。新增 helper 并在 `ProvisionLocked`、`Reset`、`Teardown`、`ReconcileEvent` 返回前调用：

```go
func (s *Service) publishGameboxes(ctx context.Context, eventID int64) {
	if s.pub == nil || eventID <= 0 {
		return
	}
	views, err := s.List(ctx, eventID)
	if err != nil {
		s.log.Warn("publish gameboxes failed", "event_id", eventID, "error", err)
		return
	}
	out := realtime.Gameboxes{Gameboxes: make([]realtime.GameboxState, 0, len(views))}
	for _, v := range views {
		out.Gameboxes = append(out.Gameboxes, realtime.GameboxState{
			ID: v.ID, TeamID: v.TeamID, TeamName: v.TeamName,
			TargetID: v.TargetID, TargetName: v.TargetName, Status: v.Status,
		})
	}
	s.pub.Publish(eventID, "gameboxes", out)
}
```

- `ProvisionLocked`：函数返回前 `s.publishGameboxes(ctx, eventID)`。
- `Reset`：拿到 `detail` 后 defer `s.publishGameboxes(ctx, detail.Gamebox.EventID)`。
- `Teardown`：返回前 `s.publishGameboxes(ctx, eventID)`。
- `ReconcileEvent`：返回前 `s.publishGameboxes(ctx, eventID)`。
- `MarkError`：`gb, err := s.q.GetGamebox(ctx, gameboxID)` 成功后 `s.publishGameboxes(ctx, gb.EventID)`。

- [ ] **Step 4: 提交事件发布与公告查询**

`internal/submission/service.go`：`Result` 增加 `SubmissionID int64`，`InsertFlagSubmission` 的返回值改为接收：

```go
	sub, err := s.q.InsertFlagSubmission(ctx, db.InsertFlagSubmissionParams{
		EventID: ev.ID, RoundID: roundRow.ID, SubmitterTeamID: teamID,
		VictimGameboxID: gb.ID, FlagHash: hash, Points: int32(points),
	})
	if err != nil { /* 保持现有的 23505 判重逻辑 */ }
	return Result{Accepted: true, Points: points, RoundSeq: roundRow.Seq, SubmissionID: sub.ID}, nil
```

`internal/store/queries/flag_submissions.sql` 追加（与 `ListRecentSubmissions` 同一组 join）：

```sql
-- name: GetSubmissionView :one
SELECT s.id, s.round_id, r.seq AS round_seq, s.submitter_team_id,
       t.name AS submitter_team_name, vt.name AS victim_team_name,
       g.target_id, tg.name AS target_name, s.points, s.created_at
FROM flag_submissions s
JOIN rounds r ON r.id=s.round_id
JOIN teams t ON t.id=s.submitter_team_id
JOIN gameboxes g ON g.id=s.victim_gamebox_id
JOIN teams vt ON vt.id=g.team_id
JOIN targets tg ON tg.id=g.target_id
WHERE s.id=$1;
```

生成：

```bash
make generate
```

`internal/httpapi/handlers.go` 追加两个发布 helper：

```go
func submissionFromRow(row db.GetSubmissionViewRow) realtime.Submission {
	return realtime.Submission{
		ID: row.ID, RoundSeq: row.RoundSeq,
		SubmitterTeamID: row.SubmitterTeamID, SubmitterTeamName: row.SubmitterTeamName,
		VictimTeamName: row.VictimTeamName, TargetName: row.TargetName,
		Points: row.Points, CreatedAt: row.CreatedAt.Time,
	}
}

func (h *Handlers) publishSubmission(ctx context.Context, eventID, submissionID int64) {
	if h.hub == nil {
		return
	}
	row, err := h.q.GetSubmissionView(ctx, submissionID)
	if err != nil {
		h.log.Warn("publish submission failed", "event_id", eventID, "submission_id", submissionID, "error", err)
		return
	}
	h.hub.Publish(eventID, "submissions", realtime.Submissions{Submissions: []realtime.Submission{submissionFromRow(row)}})
}
```

`submissionsSnapshot` 里的行映射改为复用 `submissionFromRow`（sqlc 生成的 `ListRecentSubmissionsRow` 与 `GetSubmissionViewRow` 字段一致时可直接传；若类型不同，各写一个 10 行映射函数）。

`internal/httpapi/player.go` 的 `submitFlag` 成功分支：

```go
	default:
		h.publishSubmission(r.Context(), ev.ID, res.SubmissionID)
		if h.hub != nil {
			if snapshot, err := h.scoreboardSnapshot(r.Context(), ev.ID); err == nil {
				h.hub.Publish(ev.ID, "scoreboard", snapshot)
			}
		}
		writeJSON(w, http.StatusCreated, res)
	}
```

`internal/httpapi/event_admin.go` 的 `transitionEvent` 在 `tx.Commit` 成功、审计之后：

```go
	if h.hub != nil {
		if payload, err := h.roundSnapshot(r.Context(), id); err == nil {
			h.hub.Publish(id, "round", payload)
		}
	}
```

- [ ] **Step 5: 公告 API**

`internal/httpapi/bulletins.go`：

```go
package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/realtime"
	"github.com/decimo/shrike/internal/store/db"
)

type bulletinView struct {
	ID          int64      `json:"id"`
	EventID     int64      `json:"event_id"`
	Title       string     `json:"title"`
	Body        string     `json:"body"`
	Severity    string     `json:"severity"`
	PublishedAt *time.Time `json:"published_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

func bulletinViewFromRow(row db.Bulletin) bulletinView {
	out := bulletinView{
		ID: row.ID, EventID: row.EventID, Title: row.Title, Body: row.Body,
		Severity: row.Severity, CreatedAt: row.CreatedAt.Time, UpdatedAt: row.UpdatedAt.Time,
	}
	if row.PublishedAt.Valid {
		t := row.PublishedAt.Time
		out.PublishedAt = &t
	}
	return out
}

func validSeverity(s string) bool {
	return s == "info" || s == "warning" || s == "critical"
}

func (h *Handlers) publishBulletin(eventID int64, view bulletinView) {
	if h.hub == nil || view.PublishedAt == nil {
		return
	}
	h.hub.Publish(eventID, "bulletins", realtime.Bulletins{Bulletins: []realtime.Bulletin{{
		ID: view.ID, Title: view.Title, Body: view.Body, Severity: view.Severity,
		PublishedAt: *view.PublishedAt,
	}}})
}

func (h *Handlers) listPublicBulletins(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if _, err := h.q.GetEvent(r.Context(), id); err != nil {
		writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
		return
	}
	rows, err := h.q.ListPublishedBulletins(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]bulletinView, 0, len(rows))
	for _, row := range rows {
		out = append(out, bulletinViewFromRow(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"bulletins": out})
}

func (h *Handlers) listAdminBulletins(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	if !h.requireEventExists(w, r, id) {
		return
	}
	rows, err := h.q.ListBulletinsByEvent(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]bulletinView, 0, len(rows))
	for _, row := range rows {
		out = append(out, bulletinViewFromRow(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"bulletins": out})
}

func (h *Handlers) createBulletin(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin) {
		return
	}
	var req struct {
		Title     string `json:"title"`
		Body      string `json:"body"`
		Severity  string `json:"severity"`
		Published bool   `json:"published"`
	}
	if !decodeStrictJSON(w, r, &req) {
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	req.Body = strings.TrimSpace(req.Body)
	if req.Title == "" || req.Body == "" {
		writeError(w, http.StatusBadRequest, "invalid_bulletin", "标题和内容不能为空")
		return
	}
	if req.Severity == "" {
		req.Severity = "info"
	}
	if !validSeverity(req.Severity) {
		writeError(w, http.StatusBadRequest, "invalid_severity", "公告级别不合法")
		return
	}
	su, _ := sessionFrom(r.Context())
	publishedAt := pgtype.Timestamptz{}
	if req.Published {
		publishedAt = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
	}
	row, err := h.q.CreateBulletin(r.Context(), db.CreateBulletinParams{
		EventID: id, Title: req.Title, Body: req.Body, Severity: req.Severity,
		PublishedAt: publishedAt, CreatedBy: pgtype.Int8{Int64: su.UserID, Valid: true},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	view := bulletinViewFromRow(row)
	h.auditEvent(r, &su.UserID, id, "bulletin.created", map[string]any{"bulletin_id": row.ID, "published": req.Published})
	h.publishBulletin(id, view)
	writeJSON(w, http.StatusCreated, map[string]any{"bulletin": view})
}

func (h *Handlers) loadBulletin(w http.ResponseWriter, r *http.Request, eventID int64) (db.Bulletin, bool) {
	bulletinID, err := strconv.ParseInt(chi.URLParam(r, "bulletinID"), 10, 64)
	if err != nil || bulletinID <= 0 {
		writeError(w, http.StatusBadRequest, "bad_bulletin_id", "公告 ID 不合法")
		return db.Bulletin{}, false
	}
	row, err := h.q.GetBulletin(r.Context(), bulletinID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.EventID != eventID) {
		writeError(w, http.StatusNotFound, "bulletin_not_found", "公告不存在")
		return db.Bulletin{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return db.Bulletin{}, false
	}
	return row, true
}

func (h *Handlers) updateBulletin(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin) {
		return
	}
	row, ok := h.loadBulletin(w, r, id)
	if !ok {
		return
	}
	var req struct {
		Title    string `json:"title"`
		Body     string `json:"body"`
		Severity string `json:"severity"`
	}
	if !decodeStrictJSON(w, r, &req) {
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	req.Body = strings.TrimSpace(req.Body)
	if req.Title == "" || req.Body == "" {
		writeError(w, http.StatusBadRequest, "invalid_bulletin", "标题和内容不能为空")
		return
	}
	if !validSeverity(req.Severity) {
		writeError(w, http.StatusBadRequest, "invalid_severity", "公告级别不合法")
		return
	}
	if err := h.q.UpdateBulletin(r.Context(), db.UpdateBulletinParams{
		ID: row.ID, Title: req.Title, Body: req.Body, Severity: req.Severity,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, id, "bulletin.updated", map[string]any{"bulletin_id": row.ID})
	row.Title, row.Body, row.Severity = req.Title, req.Body, req.Severity
	view := bulletinViewFromRow(row)
	h.publishBulletin(id, view)
	writeJSON(w, http.StatusOK, map[string]any{"bulletin": view})
}

func (h *Handlers) publishBulletinHandler(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin) {
		return
	}
	row, ok := h.loadBulletin(w, r, id)
	if !ok {
		return
	}
	su, _ := sessionFrom(r.Context())
	if !row.PublishedAt.Valid {
		rows, err := h.q.PublishBulletin(r.Context(), row.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		if rows == 0 {
			// 并发发布已经落库，重读后按当前状态返回。
			if latest, err := h.q.GetBulletin(r.Context(), row.ID); err == nil {
				row = latest
			}
		} else {
			row.PublishedAt = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
		}
		h.auditEvent(r, &su.UserID, id, "bulletin.published", map[string]any{"bulletin_id": row.ID})
	}
	view := bulletinViewFromRow(row)
	h.publishBulletin(id, view)
	writeJSON(w, http.StatusOK, map[string]any{"bulletin": view})
}

func (h *Handlers) deleteBulletin(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin) {
		return
	}
	row, ok := h.loadBulletin(w, r, id)
	if !ok {
		return
	}
	if err := h.q.DeleteBulletin(r.Context(), row.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, id, "bulletin.deleted", map[string]any{"bulletin_id": row.ID})
	if h.hub != nil {
		h.hub.Publish(id, "bulletins", realtime.Bulletins{DeletedID: row.ID})
	}
	w.WriteHeader(http.StatusNoContent)
}
```

`ws.go` 与 `handlers.go` 里的 `bulletinFromRow`（Task 3 的临时实现）删除，统一改成调用 `bulletinViewFromRow` 再转换，避免两份字段映射：

```go
func publishedBulletinFromRow(row db.Bulletin) realtime.Bulletin {
	view := bulletinViewFromRow(row)
	out := realtime.Bulletin{ID: view.ID, Title: view.Title, Body: view.Body, Severity: view.Severity}
	if view.PublishedAt != nil {
		out.PublishedAt = *view.PublishedAt
	}
	return out
}
```

`bulletinsSnapshot` 用它替换 Task 3 的实现。

- [ ] **Step 6: 路由**

`router.go` `/api` 组内：

```go
		r.Get("/events/{id}/bulletins", h.listPublicBulletins)
```

`/admin` 组内：

```go
			r.Get("/events/{id}/bulletins", h.requireSession(h.listAdminBulletins))
			r.Post("/events/{id}/bulletins", h.requireSession(h.createBulletin))
			r.Patch("/events/{id}/bulletins/{bulletinID}", h.requireSession(h.updateBulletin))
			r.Delete("/events/{id}/bulletins/{bulletinID}", h.requireSession(h.deleteBulletin))
			r.Post("/events/{id}/bulletins/{bulletinID}/publish", h.requireSession(h.publishBulletinHandler))
```

`cmd/server/main.go` 在构造服务前创建 hub 与 publisher：

```go
	realtimeHub := realtime.New(512, 64)
	publisher := realtime.NewPublisher(realtimeHub)
```

`gamebox.NewService` 传 `Publisher: publisher`，`round.New` 传 `Publisher: publisher`，`httpapi.New` 传 `Hub: realtimeHub`。

- [ ] **Step 7: 测试**

`internal/httpapi/bulletins_test.go` 覆盖：

1. 草稿不可见：管理员 `POST`（`published:false`）后公开 `GET` 为空、`sub` 无事件；`POST .../publish` 后公开 `GET` 有 1 条，订阅者收到 `bulletins` 事件。
2. RBAC：普通队伍成员 `POST` 返回 403；referee 可以 `GET` 管理列表但不能 `POST`。
3. 校验：空标题 400、非法 severity 400。
4. 更新已发布公告：`PATCH` 后订阅者收到新标题；`DELETE` 后公开列表为空，订阅者收到 `deleted_id`。

关键断言片段：

```go
	sub, _, _, err := hub.Subscribe(ctx, eventID, []string{"bulletins"}, 0)
	if err != nil { t.Fatalf("subscribe: %v", err) }
	defer sub.Close()
	body := `{"title":"维护通知","body":"十分钟后开始","severity":"warning","published":true}`
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create bulletin status = %d: %s", rec.Code, rec.Body.String())
	}
	select {
	case ev := <-sub.Events():
		payload := ev.Data.(realtime.Bulletins)
		if len(payload.Bulletins) != 1 || payload.Bulletins[0].Title != "维护通知" {
			t.Fatalf("bulletin event = %+v", payload)
		}
	case <-time.After(time.Second):
		t.Fatalf("no bulletin event")
	}
```

Run:

```bash
make generate
go build ./...
go test ./internal/realtime
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run 'TestBulletins|TestBulletin' -v
```

Expected: PASS。

- [ ] **Step 8: 提交**

```bash
git add internal cmd/server/main.go
git commit -m "feat: publish realtime events and add bulletin API"
```

---

### Task 5: 临时榜、gameboxes 快照升级与 admin overview

**Files:**
- Modify: `internal/httpapi/handlers.go`（`scoreboardSnapshot`、`gameboxesSnapshot`）
- Create: `internal/httpapi/overview.go`
- Test: `internal/httpapi/live_score_test.go`
- Test: `internal/httpapi/overview_test.go`
- Modify: `internal/store/queries/flag_submissions.sql`（`CountValidSubmissionsByEvent`）
- Generate: `internal/store/db/*.sql.go`
- Modify: `internal/httpapi/router.go`

**Interfaces:**
- Produces:
  - `GET /api/admin/events/:id/overview`
  - `scoreboardSnapshot`：`live_attack`/`live_total`/`rank`/`history`，无 Flag 字段
  - `gameboxesSnapshot`：附带当前回合的 `checks`
- 规则：fixed 下每次有效提交加目标的 `attack_points`；split 下按 victim gamebox 分组、按 distinct 提交队伍均分（floor），余数给该组最早提交。`live_total = 最新已结算 cumulative_total + 本回合 live_attack + 本回合调整分`。

- [ ] **Step 1: 写临时榜失败测试**

`internal/httpapi/live_score_test.go`：

```go
package httpapi

import (
	"context"
	"testing"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/realtime"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

type liveEnv struct {
	h       *Handlers
	eventID int64
	blueID  int64
	greenID int64
	redBox  int64
}

func newLiveEnv(t *testing.T, rules string, attackPoints int32) liveEnv {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := newHandlers(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status,rules) VALUES ('live','tok','running',$1::jsonb) RETURNING id`,
		rules).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	team := func(name string) int64 {
		var id int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,$2,$3,'approved') RETURNING id`,
			eventID, name, "inv-"+name).Scan(&id); err != nil {
			t.Fatalf("insert team %s: %v", name, err)
		}
		return id
	}
	blue, red, green := team("Blue"), team("Red"), team("Green")
	var targetID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id,name,image,internal_port,attack_points)
		 VALUES ($1,'web','img',80,$2) RETURNING id`, eventID, attackPoints).Scan(&targetID); err != nil {
		t.Fatalf("insert target: %v", err)
	}
	box := func(teamID int64) int64 {
		var id int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO gameboxes (event_id,team_id,target_id,status) VALUES ($1,$2,$3,'running') RETURNING id`,
			eventID, teamID, targetID).Scan(&id); err != nil {
			t.Fatalf("insert gamebox: %v", err)
		}
		return id
	}
	box(blue)
	redBox := box(red)
	box(green)
	// 已结算回合，作为 live 的基数。
	var settledID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at)
		 VALUES ($1,1,'settled',now()-interval '10 minutes',now()-interval '5 minutes') RETURNING id`,
		eventID).Scan(&settledID); err != nil {
		t.Fatalf("insert settled round: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO score_snapshots (round_id,team_id,attack_points,defense_points,adjustment_points,round_total,cumulative_total,rank)
		 VALUES ($1,$2,0,0,0,0,1000,1)`, settledID, blue); err != nil {
		t.Fatalf("insert snapshot: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at)
		 VALUES ($1,2,'running',now(),now()+interval '5 minutes')`, eventID); err != nil {
		t.Fatalf("insert running round: %v", err)
	}
	return liveEnv{h: h, eventID: eventID, blueID: blue, greenID: green, redBox: redBox}
}

func (e liveEnv) submit(t *testing.T, submitterID int64, at string) {
	t.Helper()
	if _, err := e.h.pool.Exec(context.Background(),
		`INSERT INTO flag_submissions (event_id,round_id,submitter_team_id,victim_gamebox_id,flag_hash,is_valid,points,created_at)
		 SELECT $1,id,$2,$3,'\x0102'::bytea,true,0,$4::timestamptz FROM rounds WHERE event_id=$1 AND status='running'`,
		e.eventID, submitterID, e.redBox, at); err != nil {
		t.Fatalf("insert submission: %v", err)
	}
}

func scoreOf(t *testing.T, snap any, teamID int64) (attack, total int32) {
	t.Helper()
	scores := snap.(realtime.Scoreboard).Scores
	for _, row := range scores {
		if row.TeamID == teamID {
			return row.Attack, row.Total
		}
	}
	t.Fatalf("team %d missing from %+v", teamID, scores)
	return 0, 0
}
```

（`scoreOf` 的 import 需要 `internal/realtime`。）

```go
func TestLiveScoreSplitSharedAndRemainder(t *testing.T) {
	env := newLiveEnv(t, `{"attack_mode":"split"}`, 101)
	env.submit(t, env.blueID, "2026-11-29T10:00:00Z")
	env.submit(t, env.greenID, "2026-11-29T10:00:01Z")
	env.submit(t, env.blueID, "2026-11-29T10:00:02Z")

	snap, err := env.h.scoreboardSnapshot(context.Background(), env.eventID)
	if err != nil {
		t.Fatalf("scoreboardSnapshot: %v", err)
	}
	if snap.Mode != "split" || snap.RoundSeq != 2 {
		t.Fatalf("snapshot meta = %+v", snap)
	}
	blueAttack, blueTotal := scoreOf(t, snap, env.blueID)
	greenAttack, _ := scoreOf(t, snap, env.greenID)
	// 101 分、2 支队伍：最早的 Blue 51，Green 50；Blue 的第二次提交不重复计分。
	if blueAttack != 51 || greenAttack != 50 {
		t.Fatalf("split attack = blue %d green %d", blueAttack, greenAttack)
	}
	if blueTotal != 1051 {
		t.Fatalf("blue live total = %d, want 1000+51", blueTotal)
	}
}

func TestLiveScoreFixedCountsEachSubmission(t *testing.T) {
	env := newLiveEnv(t, `{"attack_mode":"fixed"}`, 100)
	env.submit(t, env.blueID, "2026-11-29T10:00:00Z")
	env.submit(t, env.greenID, "2026-11-29T10:00:01Z")
	snap, err := env.h.scoreboardSnapshot(context.Background(), env.eventID)
	if err != nil {
		t.Fatalf("scoreboardSnapshot: %v", err)
	}
	if attack, _ := scoreOf(t, snap, env.blueID); attack != 100 {
		t.Fatalf("blue fixed attack = %d", attack)
	}
	if len(snap.History) == 0 || snap.History[0].Total != 1000 {
		t.Fatalf("history = %+v", snap.History)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run TestLiveScore -v
```

Expected: FAIL（`live_attack` 全为 0、`History` 为空）。

- [ ] **Step 3: 实现临时榜与 checks 快照**

`scoreboardSnapshot` 改为：

```go
func (h *Handlers) scoreboardSnapshot(ctx context.Context, eventID int64) (realtime.Scoreboard, error) {
	ev, err := h.q.GetEvent(ctx, eventID)
	if err != nil {
		return realtime.Scoreboard{}, err
	}
	rules, err := event.ParseRules(ev.Rules)
	if err != nil {
		rules = event.DefaultRules()
	}
	out := realtime.Scoreboard{
		Mode: rules.AttackMode, Scores: []realtime.ScoreRow{}, History: []realtime.ScorePoint{},
	}

	base := map[int64]int32{}
	previous, err := h.q.ListLatestSnapshots(ctx, eventID)
	if err != nil {
		return realtime.Scoreboard{}, err
	}
	for _, row := range previous {
		base[row.TeamID] = row.CumulativeTotal
	}

	teams, err := h.q.ListApprovedTeamsByEvent(ctx, eventID)
	if err != nil {
		return realtime.Scoreboard{}, err
	}

	attack := map[int64]int32{}
	adjustments := map[int64]int32{}
	roundRow, err := h.q.GetRunningRound(ctx, eventID)
	if err == nil {
		out.RoundSeq = roundRow.Seq
		subs, err := h.q.ListValidSubmissionsWithTarget(ctx, roundRow.ID)
		if err != nil {
			return realtime.Scoreboard{}, err
		}
		if rules.AttackMode == "split" {
			addSplitAttack(subs, attack)
		} else {
			for _, sub := range subs {
				attack[sub.SubmitterTeamID] += sub.AttackPoints
			}
		}
		adj, err := h.q.SumAdjustmentsByRound(ctx, roundRow.ID)
		if err != nil {
			return realtime.Scoreboard{}, err
		}
		for _, row := range adj {
			adjustments[row.TeamID] = row.Points
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return realtime.Scoreboard{}, err
	}

	for _, team := range teams {
		out.Scores = append(out.Scores, realtime.ScoreRow{
			TeamID: team.ID, TeamName: team.Name,
			Attack: attack[team.ID],
			Total:  base[team.ID] + attack[team.ID] + adjustments[team.ID],
		})
	}
	sort.Slice(out.Scores, func(i, j int) bool {
		if out.Scores[i].Total != out.Scores[j].Total {
			return out.Scores[i].Total > out.Scores[j].Total
		}
		return out.Scores[i].TeamName < out.Scores[j].TeamName
	})
	for i := range out.Scores {
		out.Scores[i].Rank = int32(i + 1)
	}

	history, err := h.q.ListSnapshotsByEvent(ctx, eventID)
	if err != nil {
		return realtime.Scoreboard{}, err
	}
	cutoff := int32(0)
	if len(history) > 0 {
		cutoff = history[len(history)-1].RoundSeq - 29
	}
	for _, row := range history {
		if row.RoundSeq >= cutoff {
			out.History = append(out.History, realtime.ScorePoint{
				RoundSeq: row.RoundSeq, TeamID: row.TeamID, Total: row.CumulativeTotal,
			})
		}
	}
	return out, nil
}

// addSplitAttack mirrors scoring.Settle: each victim gamebox's target points are
// shared equally between distinct submitting teams; the remainder goes to the
// earliest submission. A team's later submissions on the same box add nothing.
func addSplitAttack(subs []db.ListValidSubmissionsWithTargetRow, out map[int64]int32) {
	groups := map[int64][]db.ListValidSubmissionsWithTargetRow{}
	for _, sub := range subs {
		groups[sub.VictimGameboxID] = append(groups[sub.VictimGameboxID], sub)
	}
	for _, group := range groups {
		sort.Slice(group, func(i, j int) bool {
			if !group[i].CreatedAt.Time.Equal(group[j].CreatedAt.Time) {
				return group[i].CreatedAt.Time.Before(group[j].CreatedAt.Time)
			}
			return group[i].ID < group[j].ID
		})
		unique := map[int64]bool{}
		for _, sub := range group {
			unique[sub.SubmitterTeamID] = true
		}
		n := int32(len(unique))
		if n == 0 {
			continue
		}
		share := group[0].AttackPoints / n
		remainder := group[0].AttackPoints % n
		seen := map[int64]bool{}
		for i, sub := range group {
			if seen[sub.SubmitterTeamID] {
				continue
			}
			seen[sub.SubmitterTeamID] = true
			points := share
			if i == 0 {
				points += remainder
			}
			out[sub.SubmitterTeamID] += points
		}
	}
}
```

`gameboxesSnapshot` 在 `List` 之后追加当前回合的 checks：

```go
	row, err := h.q.GetLatestRound(ctx, eventID)
	if err == nil {
		checks, err := h.q.ListLatestCheckResults(ctx, row.ID)
		if err != nil {
			return out, err
		}
		out.Checks = make([]realtime.CheckState, 0, len(checks))
		for _, check := range checks {
			out.Checks = append(out.Checks, realtime.CheckState{
				GameboxID: check.GameboxID, Status: check.Status, CheckedAt: check.CheckedAt.Time,
			})
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
```

- [ ] **Step 4: 实现 overview**

`internal/store/queries/flag_submissions.sql` 追加：

```sql
-- name: CountValidSubmissionsByEvent :one
SELECT count(*) FROM flag_submissions WHERE event_id=$1 AND is_valid;
```

`internal/httpapi/overview.go`：

```go
package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/decimo/shrike/internal/store/db"
)

type overviewGameboxes struct {
	Pending int32 `json:"pending"`
	Creating int32 `json:"creating"`
	Running int32 `json:"running"`
	Stopped int32 `json:"stopped"`
	Error   int32 `json:"error"`
	Removed int32 `json:"removed"`
	Total   int32 `json:"total"`
}

type overviewChecks struct {
	OK     int32 `json:"ok"`
	Mumble int32 `json:"mumble"`
	Down   int32 `json:"down"`
	Error  int32 `json:"error"`
	Total  int32 `json:"total"`
}

type overviewSubmissions struct {
	Total      int64 `json:"total"`
	LastMinute int64 `json:"last_minute"`
}

type overviewView struct {
	EventID     int64               `json:"event_id"`
	EventStatus string              `json:"event_status"`
	Round       *realtime.RoundInfo `json:"round"`
	Gameboxes   overviewGameboxes   `json:"gameboxes"`
	Checks      overviewChecks      `json:"checks"`
	Submissions overviewSubmissions `json:"submissions"`
}

func (h *Handlers) eventOverview(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	ev, err := h.q.GetEvent(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
		return
	}
	out := overviewView{EventID: ev.ID, EventStatus: ev.Status}

	row, err := h.q.GetLatestRound(r.Context(), id)
	if err == nil && (row.Status == "running" || row.Status == "settling") {
		out.Round = roundInfoFromRow(row)
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}

	boxes, err := h.q.CountGameboxesByStatus(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	for _, item := range boxes {
		switch item.Status {
		case "pending":
			out.Gameboxes.Pending = item.Count
		case "creating":
			out.Gameboxes.Creating = item.Count
		case "running":
			out.Gameboxes.Running = item.Count
		case "stopped":
			out.Gameboxes.Stopped = item.Count
		case "error":
			out.Gameboxes.Error = item.Count
		case "removed":
			out.Gameboxes.Removed = item.Count
		}
		out.Gameboxes.Total += item.Count
	}

	if out.Round != nil {
		checks, err := h.q.CountChecksByStatusForRound(r.Context(), out.Round.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		for _, item := range checks {
			switch item.Status {
			case "ok":
				out.Checks.OK = item.Count
			case "mumble":
				out.Checks.Mumble = item.Count
			case "down":
				out.Checks.Down = item.Count
			case "error":
				out.Checks.Error = item.Count
			}
			out.Checks.Total += item.Count
		}
	}

	out.Submissions.Total, err = h.q.CountValidSubmissionsByEvent(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out.Submissions.LastMinute, err = h.q.CountSubmissionsSince(r.Context(), db.CountSubmissionsSinceParams{
		EventID: id, CreatedAt: pgtype.Timestamptz{Time: time.Now().Add(-time.Minute), Valid: true},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"overview": out})
}
```

（`overview.go` 需要 `github.com/jackc/pgx/v5/pgtype` 和 `internal/realtime`。）

`router.go` `/admin` 组内：

```go
			r.Get("/events/{id}/overview", h.requireSession(h.eventOverview))
```

- [ ] **Step 5: overview 测试**

`internal/httpapi/overview_test.go`：新建 `newOverviewEnv`（结构同 `newScoresEnv`，事件 `status='running'`），插入两个 running、一个 error 的 gamebox，当前回合 2 个 ok、1 个 down 的 check，3 条提交（其中 1 条 `created_at=now()`）。用管理员会话请求 `GET /api/admin/events/:id/overview`，拿到 `rec *httptest.ResponseRecorder` 后断言：

```go
	var body struct {
		Overview overviewView `json:"overview"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Overview.Gameboxes.Running != 2 || body.Overview.Gameboxes.Error != 1 {
		t.Fatalf("gameboxes = %+v", body.Overview.Gameboxes)
	}
	if body.Overview.Checks.OK != 2 || body.Overview.Checks.Down != 1 {
		t.Fatalf("checks = %+v", body.Overview.Checks)
	}
	if body.Overview.Submissions.Total != 3 || body.Overview.Submissions.LastMinute != 1 {
		t.Fatalf("submissions = %+v", body.Overview.Submissions)
	}
	if strings.Contains(strings.ToLower(rec.Body.String()), "flag") {
		t.Fatalf("overview leaked flag field: %s", rec.Body.String())
	}
```

再补一条：referee 可以读，普通队伍成员 403。

Run:

```bash
make generate
go build ./...
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run 'TestLiveScore|TestOverview' -v
```

Expected: PASS。

- [ ] **Step 6: 提交**

```bash
git add internal
git commit -m "feat: add live scoreboard, check snapshot and admin overview"
```

---

### Task 6: 前端实时客户端与 `/screen` 路由

**Files:**
- Create: `web/src/lib/realtime.ts`
- Test: `web/src/lib/realtime.test.ts`
- Modify: `web/src/lib/types.ts`
- Create: `web/src/pages/screen/state.ts`
- Test: `web/src/pages/screen/state.test.ts`
- Create: `web/src/pages/screen/ScreenPage.tsx`
- Modify: `web/src/router.tsx`
- Modify: `web/src/components/AppShell.tsx`
- Modify: `web/vite.config.ts`（dev 代理转发 WebSocket）

**Interfaces:**
- Produces:
  - `connectRealtime(opts)`：原生 WebSocket、断线指数退避、`since=<lastSeq>` 重连、按 seq 去重
  - `applyMessage(state, msg)`：snapshot 全量替换、event 局部合并
  - `/screen?token=...` 路由；`AppShell` 在该路径隐藏导航
- Consumes: `GET /api/screen/:token`、`/api/ws`。

- [ ] **Step 1: 扩展类型**

`web/src/lib/types.ts` 追加（与 `internal/realtime/payloads.go` 逐字段对应）：

```ts
export type RealtimeTopic = 'scoreboard' | 'gameboxes' | 'submissions' | 'bulletins' | 'round'

export type ScoreRow = {
  team_id: number
  team_name: string
  live_attack: number
  live_total: number
  rank: number
}

export type ScorePoint = { round_seq: number; team_id: number; cumulative_total: number }

export type ScoreboardPayload = {
  round_seq: number
  mode: 'fixed' | 'split'
  scores: ScoreRow[]
  history?: ScorePoint[]
}

export type GameboxState = {
  id: number
  team_id: number
  team_name: string
  target_id: number
  target_name: string
  status: 'pending' | 'creating' | 'running' | 'stopped' | 'error' | 'removed'
}

export type CheckState = {
  gamebox_id: number
  status: 'ok' | 'mumble' | 'down' | 'error'
  checked_at: string
}

export type GameboxesPayload = { gameboxes?: GameboxState[]; checks?: CheckState[] }

export type SubmissionRow = {
  id: number
  round_seq: number
  submitter_team_id: number
  submitter_team_name: string
  victim_team_name: string
  target_name: string
  points: number
  created_at: string
}

export type SubmissionsPayload = { submissions?: SubmissionRow[] }

export type BulletinRow = {
  id: number
  title: string
  body: string
  severity: 'info' | 'warning' | 'critical'
  published_at: string
}

export type BulletinsPayload = { bulletins?: BulletinRow[]; deleted_id?: number }

export type RoundInfo = {
  id: number
  seq: number
  status: string
  started_at: string | null
  ended_at: string | null
  paused_at: string | null
}

export type RoundPayload = { event_status: EventStatus; round: RoundInfo | null }

export type ScreenEvent = {
  event_id: number
  name: string
  status: EventStatus
  round_duration_seconds: number
  topics: RealtimeTopic[]
}

export type RealtimeMessage = {
  type: 'snapshot' | 'event' | 'error'
  topic: RealtimeTopic
  seq: number
  data: unknown
  at: string
}
```

- [ ] **Step 2: 写实时客户端测试**

`web/src/lib/realtime.test.ts`：

```ts
import { afterEach, describe, expect, it, vi } from 'vitest'
import { connectRealtime, wsURL } from './realtime'
import type { RealtimeMessage } from './types'

class FakeSocket {
  static instances: FakeSocket[] = []
  url: string
  onopen: (() => void) | null = null
  onmessage: ((event: { data: string }) => void) | null = null
  onclose: (() => void) | null = null
  onerror: (() => void) | null = null
  closed = false

  constructor(url: string) {
    this.url = url
    FakeSocket.instances.push(this)
  }
  close() {
    this.closed = true
  }
  emit(msg: RealtimeMessage) {
    this.onmessage?.({ data: JSON.stringify(msg) })
  }
  drop() {
    this.onclose?.()
  }
}

const factory = (url: string) => new FakeSocket(url) as unknown as WebSocket

describe('connectRealtime', () => {
  afterEach(() => {
    FakeSocket.instances = []
    vi.useRealTimers()
  })

  it('drops duplicate events and reconnects with since', () => {
    vi.useFakeTimers()
    const received: RealtimeMessage[] = []
    const client = connectRealtime({
      url: '/api/ws?event_id=1&topics=round',
      onMessage: (msg) => received.push(msg),
      wsFactory: factory,
    })
    const first = FakeSocket.instances[0]!
    first.onopen?.()
    first.emit({ type: 'snapshot', topic: 'round', seq: 5, data: {}, at: '' })
    first.emit({ type: 'event', topic: 'round', seq: 5, data: {}, at: '' })
    first.emit({ type: 'event', topic: 'round', seq: 6, data: {}, at: '' })
    expect(received).toHaveLength(2)

    first.drop()
    vi.advanceTimersByTime(900)
    expect(FakeSocket.instances).toHaveLength(2)
    expect(FakeSocket.instances[1]!.url).toContain('since=6')
    client.close()
  })

  it('does not reconnect after close', () => {
    vi.useFakeTimers()
    const client = connectRealtime({
      url: '/api/ws?event_id=1&topics=round',
      onMessage: () => {},
      wsFactory: factory,
    })
    client.close()
    FakeSocket.instances[0]!.drop()
    vi.advanceTimersByTime(5000)
    expect(FakeSocket.instances).toHaveLength(1)
  })
})

describe('wsURL', () => {
  it('builds the screen socket url', () => {
    const url = wsURL(7, ['scoreboard', 'round'], { token: 'abc', since: 12 })
    expect(url).toContain('/api/ws?')
    expect(url).toContain('event_id=7')
    expect(url).toContain('topics=scoreboard%2Cround')
    expect(url).toContain('token=abc')
    expect(url).toContain('since=12')
  })
})
```

- [ ] **Step 3: 运行测试确认失败**

```bash
pnpm -C web test -- realtime
```

Expected: FAIL（模块不存在）。

- [ ] **Step 4: 实现客户端**

`web/src/lib/realtime.ts`：

```ts
import type { RealtimeMessage, RealtimeTopic } from './types'

export type RealtimeStatus = 'connecting' | 'open' | 'reconnecting' | 'closed'

export function wsURL(
  eventId: number,
  topics: RealtimeTopic[],
  options: { token?: string; since?: number } = {},
): string {
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
  const params = new URLSearchParams({
    event_id: String(eventId),
    topics: topics.join(','),
  })
  if (options.token) params.set('token', options.token)
  if (options.since && options.since > 0) params.set('since', String(options.since))
  return `${proto}//${window.location.host}/api/ws?${params.toString()}`
}

export type RealtimeOptions = {
  url: string
  onMessage: (msg: RealtimeMessage) => void
  onStatus?: (status: RealtimeStatus) => void
  wsFactory?: (url: string) => WebSocket
  baseDelayMs?: number
  maxDelayMs?: number
}

export function connectRealtime(options: RealtimeOptions) {
  const factory = options.wsFactory ?? ((url: string) => new WebSocket(url))
  const baseDelay = options.baseDelayMs ?? 500
  const maxDelay = options.maxDelayMs ?? 10_000
  let socket: WebSocket | null = null
  let closed = false
  let attempt = 0
  let seq = 0
  let timer: ReturnType<typeof setTimeout> | undefined

  const open = () => {
    options.onStatus?.(attempt === 0 ? 'connecting' : 'reconnecting')
    const url = new URL(options.url, window.location.origin)
    if (url.protocol === 'http:') url.protocol = 'ws:'
    if (url.protocol === 'https:') url.protocol = 'wss:'
    if (seq > 0) url.searchParams.set('since', String(seq))
    socket = factory(url.toString())
    socket.onopen = () => {
      attempt = 0
      options.onStatus?.('open')
    }
    socket.onmessage = (event) => {
      let msg: RealtimeMessage
      try {
        msg = JSON.parse(String(event.data)) as RealtimeMessage
      } catch {
        return
      }
      if (msg.type === 'snapshot') {
        seq = Math.max(seq, msg.seq)
      } else if (msg.type === 'event') {
        if (msg.seq <= seq) return
        seq = msg.seq
      }
      options.onMessage(msg)
    }
    socket.onerror = () => socket?.close()
    socket.onclose = () => {
      if (closed) {
        options.onStatus?.('closed')
        return
      }
      attempt += 1
      const delay = Math.min(maxDelay, baseDelay * 2 ** (attempt - 1))
      options.onStatus?.('reconnecting')
      timer = setTimeout(open, delay + Math.floor(Math.random() * 250))
    }
  }

  open()

  return {
    lastSeq: () => seq,
    close() {
      closed = true
      if (timer !== undefined) clearTimeout(timer)
      socket?.close()
      options.onStatus?.('closed')
    },
  }
}
```

- [ ] **Step 5: 写状态合并测试**

`web/src/pages/screen/state.ts`：

```ts
import type {
  BulletinRow, BulletinsPayload, CheckState, GameboxState, GameboxesPayload,
  RealtimeMessage, RoundPayload, ScoreboardPayload, ScorePoint, SubmissionRow,
  SubmissionsPayload,
} from '@/lib/types'

export type ScreenState = {
  scoreboard: ScoreboardPayload
  gameboxes: Record<number, GameboxState>
  checks: Record<number, CheckState>
  submissions: SubmissionRow[]
  bulletins: BulletinRow[]
  round: RoundPayload
  history: ScorePoint[]
}

export const initialScreenState: ScreenState = {
  scoreboard: { round_seq: 0, mode: 'fixed', scores: [] },
  gameboxes: {},
  checks: {},
  submissions: [],
  bulletins: [],
  round: { event_status: 'draft', round: null },
  history: [],
}

function mapByID<T extends { id: number }>(rows: T[]): Record<number, T> {
  return Object.fromEntries(rows.map((row) => [row.id, row]))
}

function capHistory(points: ScorePoint[]): ScorePoint[] {
  return points.length > 240 ? points.slice(points.length - 240) : points
}

export function applyMessage(state: ScreenState, msg: RealtimeMessage): ScreenState {
  switch (msg.topic) {
    case 'scoreboard': {
      const data = msg.data as ScoreboardPayload
      if (msg.type === 'snapshot') {
        return {
          ...state,
          scoreboard: data,
          history: capHistory(data.history ?? []),
        }
      }
      const points = data.scores.map((row) => ({
        round_seq: data.round_seq,
        team_id: row.team_id,
        cumulative_total: row.live_total,
      }))
      return {
        ...state,
        scoreboard: { ...data, history: undefined },
        history: capHistory([...state.history, ...points]),
      }
    }
    case 'gameboxes': {
      const data = msg.data as GameboxesPayload
      if (msg.type === 'snapshot') {
        return {
          ...state,
          gameboxes: mapByID(data.gameboxes ?? []),
          checks: Object.fromEntries((data.checks ?? []).map((c) => [c.gamebox_id, c])),
        }
      }
      const gameboxes = { ...state.gameboxes }
      for (const box of data.gameboxes ?? []) gameboxes[box.id] = box
      const checks = { ...state.checks }
      for (const check of data.checks ?? []) checks[check.gamebox_id] = check
      return { ...state, gameboxes, checks }
    }
    case 'submissions': {
      const data = msg.data as SubmissionsPayload
      if (msg.type === 'snapshot') {
        return { ...state, submissions: (data.submissions ?? []).slice(0, 20) }
      }
      const incoming = data.submissions ?? []
      const seen = new Set(incoming.map((row) => row.id))
      const merged = [...incoming, ...state.submissions.filter((row) => !seen.has(row.id))]
      return { ...state, submissions: merged.slice(0, 20) }
    }
    case 'bulletins': {
      const data = msg.data as BulletinsPayload
      if (msg.type === 'snapshot') {
        return { ...state, bulletins: data.bulletins ?? [] }
      }
      let bulletins = state.bulletins.filter((item) => item.id !== data.deleted_id)
      for (const item of data.bulletins ?? []) {
        bulletins = [item, ...bulletins.filter((existing) => existing.id !== item.id)]
      }
      return { ...state, bulletins: bulletins.slice(0, 20) }
    }
    case 'round':
      return { ...state, round: msg.data as RoundPayload }
    default:
      return state
  }
}
```

`web/src/pages/screen/state.test.ts` 覆盖：

1. snapshot 全量替换（gameboxes 从数组变成 map、history 取 payload.history）。
2. scoreboard event 追加历史点且同一 seq 不会重复（去重在 `connectRealtime`，状态层只测合并）。
3. bulletins event 的 `deleted_id` 删除、同 id 更新不重复。
4. gameboxes event 只更新给出字段，未给出的 gamebox/check 保持不变。

- [ ] **Step 6: 实现页面与路由**

`web/src/pages/screen/ScreenPage.tsx`（Task 7 会替换内部布局，先保证数据链路）：

```tsx
import { useEffect, useReducer, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { api } from '@/lib/api'
import { connectRealtime, wsURL, type RealtimeStatus } from '@/lib/realtime'
import type { ScreenEvent } from '@/lib/types'
import { applyMessage, initialScreenState } from './state'

export function ScreenPage() {
  const token = new URLSearchParams(window.location.search).get('token') ?? ''
  const [status, setStatus] = useState<RealtimeStatus>('connecting')
  const [state, dispatch] = useReducer(applyMessage, initialScreenState)
  const screen = useQuery({
    queryKey: ['screen', token],
    queryFn: () => api<ScreenEvent>(`/screen/${encodeURIComponent(token)}`),
    enabled: token !== '',
    retry: false,
  })

  useEffect(() => {
    if (!screen.data) return
    const client = connectRealtime({
      url: wsURL(screen.data.event_id, screen.data.topics, { token }),
      onMessage: (msg) => dispatch(msg),
      onStatus: setStatus,
    })
    return () => client.close()
  }, [screen.data, token])

  if (!token) {
    return <p className="p-10 text-2xl text-red-300">缺少大屏凭证（?token=…）</p>
  }
  if (screen.isError) {
    return <p className="p-10 text-2xl text-red-300">大屏凭证无效</p>
  }
  if (!screen.data) {
    return <p className="p-10 text-2xl text-slate-300">正在连接大屏…</p>
  }
  return (
    <section className="min-h-screen bg-slate-950 p-8 text-slate-100" data-testid="screen">
      <header className="flex items-baseline justify-between">
        <h1 className="text-4xl font-semibold tracking-wide">{screen.data.name}</h1>
        <span className="text-sm uppercase tracking-widest text-slate-400">{status}</span>
      </header>
      <p className="mt-4 text-slate-400">
        回合 {state.round.round?.seq ?? '—'} · {state.scoreboard.scores.length} 支队伍 ·{' '}
        {state.submissions.length} 条最近提交
      </p>
    </section>
  )
}
```

`router.tsx` 增加：

```tsx
import { ScreenPage } from './pages/screen/ScreenPage'

const screenRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/screen',
  component: ScreenPage,
})

export const router = createRouter({
  routeTree: rootRoute.addChildren([
    indexRoute,
    loginRoute,
    setupRoute,
    adminRoute,
    adminEventsRoute,
    adminEventDetailRoute,
    screenRoute,
  ]),
})
```

`AppShell.tsx` 用路由状态隐藏导航（大屏是独立布局）。在 `Root` 函数体开头插入：

```tsx
import { Link, Outlet, useRouterState } from '@tanstack/react-router'

export function Root() {
  const pathname = useRouterState({ select: (state) => state.location.pathname })
  if (pathname.startsWith('/screen')) {
    return <Outlet />
  }
  // 下面的现有 header/main/Toaster 布局原样保留
```

`vite.config.ts` 的 dev 代理要转发 WebSocket，否则 `pnpm dev` 下大屏连不上：

```ts
  server: { proxy: { '/api': { target: 'http://localhost:8080', ws: true } } },
```

- [ ] **Step 7: 运行测试与构建**

```bash
pnpm -C web test -- realtime state
pnpm -C web build
```

Expected: PASS、构建通过。

- [ ] **Step 8: 提交**

```bash
git add web/src
git commit -m "feat: add realtime client and screen route"
```

---

### Task 7: 大屏组件

**Files:**
- Create: `web/src/pages/screen/RoundClock.tsx`
- Test: `web/src/pages/screen/RoundClock.test.tsx`
- Create: `web/src/pages/screen/ScoreBoard.tsx`
- Test: `web/src/pages/screen/ScoreBoard.test.tsx`
- Create: `web/src/pages/screen/SlaMatrix.tsx`
- Test: `web/src/pages/screen/SlaMatrix.test.tsx`
- Create: `web/src/pages/screen/AttackFeed.tsx`
- Test: `web/src/pages/screen/AttackFeed.test.tsx`
- Create: `web/src/pages/screen/BulletinTicker.tsx`
- Test: `web/src/pages/screen/BulletinTicker.test.tsx`
- Create: `web/src/pages/screen/ScoreRaceChart.tsx`
- Test: `web/src/pages/screen/ScoreRaceChart.test.tsx`
- Modify: `web/src/pages/screen/ScreenPage.tsx`

**Interfaces:**
- 纯函数：`roundRemainingMs(round, nowMs)`、`buildSeries(history, scores)`
- 组件只读 props，不自行请求数据；所有动画在 `prefers-reduced-motion: reduce` 下关闭。

- [ ] **Step 1: 倒计时**

`RoundClock.tsx`：

```tsx
import { useEffect, useState } from 'react'
import type { EventStatus, RoundInfo } from '@/lib/types'

export function roundRemainingMs(round: RoundInfo | null, nowMs: number): number {
  if (!round || round.status === 'settled' || round.status === 'aborted') return 0
  if (round.status === 'settling') return 0
  const end = round.ended_at ? Date.parse(round.ended_at) : 0
  const effectNow = round.paused_at ? Date.parse(round.paused_at) : nowMs
  return Math.max(0, end - effectNow)
}

export function formatClock(ms: number): string {
  const total = Math.ceil(ms / 1000)
  const minutes = Math.floor(total / 60)
  const seconds = total % 60
  return `${String(minutes).padStart(2, '0')}:${String(seconds).padStart(2, '0')}`
}

export function RoundClock({
  round,
  eventStatus,
  now = Date.now(),
}: {
  round: RoundInfo | null
  eventStatus: EventStatus
  now?: number
}) {
  const [tick, setTick] = useState(0)
  useEffect(() => setTick(0), [round?.id])
  useEffect(() => {
    if (round?.paused_at || (eventStatus !== 'running' && eventStatus !== 'paused')) return
    const id = window.setInterval(() => setTick((value) => value + 1), 1000)
    return () => window.clearInterval(id)
  }, [round?.paused_at, eventStatus])

  const remaining = roundRemainingMs(round, now + tick * 1000)
  const paused = Boolean(round?.paused_at)
  return (
    <div className="rounded-2xl border border-white/10 bg-slate-900/80 p-6 text-center" data-testid="round-clock">
      <p className="text-sm uppercase tracking-[0.3em] text-slate-400">
        {paused ? '回合暂停' : '本回合剩余'}
      </p>
      <p
        className={`mt-2 font-mono text-6xl font-bold tabular-nums ${remaining < 30_000 ? 'text-red-400' : 'text-cyan-300'}`}
        aria-live="polite"
      >
        {formatClock(remaining)}
      </p>
      <p className="mt-2 text-sm text-slate-500">
        第 {round?.seq ?? '—'} 回合 · {round?.status ?? eventStatus}
      </p>
    </div>
  )
}
```

`RoundClock.test.tsx`：

```tsx
import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { RoundClock, formatClock, roundRemainingMs } from './RoundClock'

const round = {
  id: 1, seq: 3, status: 'running',
  started_at: '2026-11-29T10:00:00Z', ended_at: '2026-11-29T10:05:00Z', paused_at: null,
}

describe('RoundClock', () => {
  it('formats minutes and seconds', () => {
    expect(formatClock(61_000)).toBe('01:01')
    expect(formatClock(0)).toBe('00:00')
  })

  it('freezes while paused', () => {
    const paused = { ...round, paused_at: '2026-11-29T10:01:00Z' }
    expect(roundRemainingMs(paused, Date.parse('2026-11-29T10:04:00Z'))).toBe(240_000)
  })

  it('renders the remaining time', () => {
    render(<RoundClock round={round} eventStatus="running" now={Date.parse('2026-11-29T10:04:00Z')} />)
    expect(screen.getByText('01:00')).toBeInTheDocument()
  })
})
```

- [ ] **Step 2: 排行榜**

`ScoreBoard.tsx`：

```tsx
import type { ScoreRow } from '@/lib/types'

export function ScoreBoard({ scores }: { scores: ScoreRow[] }) {
  return (
    <section className="rounded-2xl border border-white/10 bg-slate-900/80 p-5" aria-label="实时排行榜">
      <h2 className="mb-3 text-sm uppercase tracking-[0.3em] text-slate-400">实时排行</h2>
      <table className="w-full text-left">
        <thead>
          <tr className="text-xs uppercase tracking-widest text-slate-500">
            <th className="w-16 py-2">#</th>
            <th>队伍</th>
            <th className="w-24 text-right">攻击</th>
            <th className="w-28 text-right">总分</th>
          </tr>
        </thead>
        <tbody>
          {scores.map((row) => (
            <tr
              key={row.team_id}
              className="border-t border-white/5 transition-transform duration-700 ease-out motion-reduce:transition-none"
              data-testid={`score-row-${row.team_id}`}
            >
              <td className="py-3 font-mono text-xl text-slate-500">{row.rank}</td>
              <td className="py-3 text-xl font-medium">{row.team_name}</td>
              <td className="py-3 text-right font-mono text-cyan-300">+{row.live_attack}</td>
              <td className="py-3 text-right font-mono text-2xl font-bold text-slate-100">
                {row.live_total}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      {scores.length === 0 && <p className="py-6 text-center text-slate-500">暂无分数</p>}
    </section>
  )
}
```

`ScoreBoard.test.tsx`：给两行乱序输入，断言渲染顺序与输入一致（服务端已排好），并断言分数文本。

- [ ] **Step 3: SLA 矩阵**

`SlaMatrix.tsx`：

```tsx
import type { CheckState, GameboxState } from '@/lib/types'

const cellClass: Record<string, string> = {
  ok: 'bg-emerald-500/80',
  mumble: 'bg-amber-400/80',
  down: 'bg-red-500/80',
  error: 'bg-red-700/80',
}

export function SlaMatrix({
  gameboxes,
  checks,
}: {
  gameboxes: GameboxState[]
  checks: Record<number, CheckState>
}) {
  const teams = Array.from(new Map(gameboxes.map((box) => [box.team_id, box.team_name])).entries())
  const targets = Array.from(new Map(gameboxes.map((box) => [box.target_id, box.target_name])).entries())
  const byKey = new Map(gameboxes.map((box) => [`${box.team_id}:${box.target_id}`, box]))

  return (
    <section className="rounded-2xl border border-white/10 bg-slate-900/80 p-5" aria-label="服务矩阵">
      <h2 className="mb-3 text-sm uppercase tracking-[0.3em] text-slate-400">服务状态</h2>
      <div className="grid gap-1" style={{ gridTemplateColumns: `8rem repeat(${targets.length}, minmax(0, 1fr))` }}>
        <span />
        {targets.map(([id, name]) => (
          <span key={id} className="truncate px-1 text-center text-xs text-slate-500">
            {name}
          </span>
        ))}
        {teams.map(([teamID, teamName]) => (
          <div key={teamID} className="contents">
            <span className="truncate py-1 text-sm text-slate-300">{teamName}</span>
            {targets.map(([targetID]) => {
              const box = byKey.get(`${teamID}:${targetID}`)
              const check = box ? checks[box.id] : undefined
              const status = box?.status ?? 'missing'
              const tone = status !== 'running' ? 'bg-slate-700/70' : (check?.status ?? 'pending')
              return (
                <span
                  key={targetID}
                  data-testid={`cell-${teamID}-${targetID}`}
                  title={box ? `${teamName} / ${box.target_name}: ${check?.status ?? status}` : '未部署'}
                  className={`h-7 rounded ${cellClass[tone] ?? 'bg-slate-700/70'}`}
                />
              )
            })}
          </div>
        ))}
      </div>
      {gameboxes.length === 0 && <p className="py-6 text-center text-slate-500">暂无靶机</p>}
    </section>
  )
}
```

`SlaMatrix.test.tsx`：两个队伍 × 一个靶机，check ok 的格子有 `bg-emerald-500/80`，未部署格子是灰色；`title` 含状态。

- [ ] **Step 4: 攻击流与公告轮播**

`AttackFeed.tsx`：

```tsx
import type { SubmissionRow } from '@/lib/types'

export function AttackFeed({ submissions }: { submissions: SubmissionRow[] }) {
  return (
    <section className="rounded-2xl border border-white/10 bg-slate-900/80 p-5" aria-label="最新提交">
      <h2 className="mb-3 text-sm uppercase tracking-[0.3em] text-slate-400">攻击动态</h2>
      <ul className="space-y-2" aria-live="polite">
        {submissions.slice(0, 10).map((item) => (
          <li key={item.id} className="flex items-baseline justify-between gap-4 text-lg">
            <span className="truncate">
              <span className="font-semibold text-cyan-300">{item.submitter_team_name}</span>
              <span className="text-slate-500"> → </span>
              {item.victim_team_name}
              <span className="text-slate-500"> / </span>
              {item.target_name}
            </span>
            <span className="font-mono text-emerald-400">+{item.points}</span>
          </li>
        ))}
      </ul>
      {submissions.length === 0 && <p className="py-6 text-center text-slate-500">暂无提交</p>}
    </section>
  )
}
```

`BulletinTicker.tsx`：

```tsx
import { useEffect, useState } from 'react'
import type { BulletinRow } from '@/lib/types'

const tone: Record<BulletinRow['severity'], string> = {
  info: 'border-cyan-400/40 text-cyan-200',
  warning: 'border-amber-400/50 text-amber-200',
  critical: 'border-red-500/60 text-red-200',
}

export function BulletinTicker({ bulletins, intervalMs = 8000 }: { bulletins: BulletinRow[]; intervalMs?: number }) {
  const [index, setIndex] = useState(0)
  useEffect(() => {
    if (bulletins.length <= 1) return
    const id = window.setInterval(() => setIndex((value) => (value + 1) % bulletins.length), intervalMs)
    return () => window.clearInterval(id)
  }, [bulletins.length, intervalMs])
  useEffect(() => {
    if (index >= bulletins.length) setIndex(0)
  }, [bulletins.length, index])

  const current = bulletins[index]
  if (!current) {
    return <p className="rounded-2xl border border-white/10 bg-slate-900/80 p-5 text-slate-500">暂无公告</p>
  }
  return (
    <section
      className={`rounded-2xl border bg-slate-900/80 p-5 ${tone[current.severity]}`}
      aria-live="polite"
      aria-label="赛事公告"
      data-testid="bulletin-ticker"
    >
      <div className="flex items-center justify-between text-xs uppercase tracking-[0.3em]">
        <span>{current.severity === 'info' ? '公告' : current.severity === 'warning' ? '注意' : '紧急'}</span>
        <span>
          {index + 1}/{bulletins.length}
        </span>
      </div>
      <h3 className="mt-2 text-2xl font-semibold">{current.title}</h3>
      <p className="mt-1 line-clamp-2 text-lg text-slate-300">{current.body}</p>
    </section>
  )
}
```

测试用 `vi.useFakeTimers()` 推进 8 秒断言标题切换；`AttackFeed` 断言最多 10 条、顺序为传入顺序。

- [ ] **Step 5: 积分竞速图（原生 SVG）**

`ScoreRaceChart.tsx`：

```tsx
import type { ScorePoint, ScoreRow } from '@/lib/types'

const palette = ['#22d3ee', '#f472b6', '#facc15', '#a3e635', '#c084fc', '#fb923c']

export type Series = { teamID: number; name: string; points: { x: number; y: number }[] }

export function buildSeries(history: ScorePoint[], scores: ScoreRow[]): Series[] {
  const names = new Map(scores.map((row) => [row.team_id, row.team_name]))
  const byTeam = new Map<number, { x: number; y: number }[]>()
  for (const point of history) {
    if (!byTeam.has(point.team_id)) byTeam.set(point.team_id, [])
    byTeam.get(point.team_id)!.push({ x: point.round_seq, y: point.cumulative_total })
  }
  return Array.from(byTeam.entries()).map(([teamID, points]) => ({
    teamID,
    name: names.get(teamID) ?? `#${teamID}`,
    points: points.sort((a, b) => a.x - b.x),
  }))
}

export function ScoreRaceChart({ history, scores }: { history: ScorePoint[]; scores: ScoreRow[] }) {
  const series = buildSeries(history, scores)
  const xs = series.flatMap((item) => item.points.map((point) => point.x))
  const ys = series.flatMap((item) => item.points.map((point) => point.y))
  const minX = Math.min(...xs, 1)
  const maxX = Math.max(...xs, minX + 1)
  const maxY = Math.max(...ys, 1)

  const x = (value: number) => 40 + ((value - minX) / (maxX - minX)) * 560
  const y = (value: number) => 200 - (value / maxY) * 160

  return (
    <section className="rounded-2xl border border-white/10 bg-slate-900/80 p-5" aria-label="积分曲线">
      <h2 className="mb-3 text-sm uppercase tracking-[0.3em] text-slate-400">积分曲线</h2>
      {series.length === 0 ? (
        <p className="py-10 text-center text-slate-500">等待第一回合结算</p>
      ) : (
        <svg viewBox="0 0 640 220" role="img" aria-label="各队累计积分曲线">
          {[0, 0.5, 1].map((ratio) => (
            <line
              key={ratio}
              x1={40}
              x2={600}
              y1={200 - ratio * 160}
              y2={200 - ratio * 160}
              stroke="#334155"
              strokeDasharray="4 6"
            />
          ))}
          {series.map((item, index) => (
            <polyline
              key={item.teamID}
              data-testid={`series-${item.teamID}`}
              fill="none"
              stroke={palette[index % palette.length]}
              strokeWidth={2.5}
              points={item.points.map((point) => `${x(point.x)},${y(point.y)}`).join(' ')}
            />
          ))}
        </svg>
      )}
      <ul className="mt-2 flex flex-wrap gap-4 text-sm">
        {series.map((item, index) => (
          <li key={item.teamID} className="flex items-center gap-2 text-slate-300">
            <span className="h-2 w-4 rounded" style={{ background: palette[index % palette.length] }} />
            {item.name}
          </li>
        ))}
      </ul>
    </section>
  )
}
```

`ScoreRaceChart.test.tsx`：2 支队伍各 2 个点 → 2 条 `polyline`；空 history → “等待第一回合结算”；`buildSeries` 按 round_seq 排序。

- [ ] **Step 6: 组合 ScreenPage**

```tsx
import { AttackFeed } from './AttackFeed'
import { BulletinTicker } from './BulletinTicker'
import { RoundClock } from './RoundClock'
import { ScoreBoard } from './ScoreBoard'
import { ScoreRaceChart } from './ScoreRaceChart'
import { SlaMatrix } from './SlaMatrix'
...
  return (
    <section className="min-h-screen bg-slate-950 p-6 text-slate-100" data-testid="screen">
      <header className="mb-6 flex items-baseline justify-between">
        <h1 className="text-4xl font-semibold tracking-wide">{screen.data.name}</h1>
        <span className="text-sm uppercase tracking-widest text-slate-400">{status}</span>
      </header>
      <div className="grid gap-4 xl:grid-cols-3">
        <div className="space-y-4 xl:col-span-2">
          <RoundClock round={state.round.round} eventStatus={state.round.event_status} />
          <ScoreRaceChart history={state.history} scores={state.scoreboard.scores} />
        </div>
        <ScoreBoard scores={state.scoreboard.scores} />
        <div className="xl:col-span-2">
          <SlaMatrix
            gameboxes={Object.values(state.gameboxes)}
            checks={state.checks}
          />
        </div>
        <AttackFeed submissions={state.submissions} />
        <div className="xl:col-span-3">
          <BulletinTicker bulletins={state.bulletins} />
        </div>
      </div>
    </section>
  )
```

- [ ] **Step 7: 运行测试与构建**

```bash
pnpm -C web test
pnpm -C web build
pnpm -C web lint
```

Expected: 全部 PASS，构建与 lint 无报错。

- [ ] **Step 8: 提交**

```bash
git add web/src/pages/screen
git commit -m "feat: add big screen widgets"
```

---

### Task 8: 集成验收与文档

**Files:**
- Test: `internal/httpapi/ws_test.go`（补充集成用例）
- Test: `web/src/pages/screen/ScreenPage.test.tsx`
- Modify: `README.md`

**Interfaces:**
- Consumes: Task 1–7 的全部接口。
- Produces: M4 验收记录与运维文档。

- [ ] **Step 1: 后端集成测试**

在 `internal/httpapi/ws_test.go` 追加：

```go
func TestWSReconnectReplaysMissedEvents(t *testing.T) {
	_, _, hub, h, eventID, token := newWSEnv(t)
	path := "/api/ws?event_id=" + strconv.FormatInt(eventID, 10) + "&topics=round"
	conn := dialWS(t, h, path, token)
	readWS(t, conn) // snapshot
	hub.Publish(eventID, "round", "first")
	first := readWS(t, conn)
	_ = conn.Close()

	hub.Publish(eventID, "round", "missed")
	conn2 := dialWS(t, h, path+"&since="+strconv.FormatUint(first.Seq, 10), token)
	msg := readWS(t, conn2)
	if msg.Type != "event" || msg.Data != "missed" {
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
	if msg := readWS(t, conn); msg.Type != "snapshot" {
		t.Fatalf("stale since frame = %+v", msg)
	}
}

func TestWSTeamCannotSubscribeGameboxes(t *testing.T) {
	pool, _, _, h, eventID, _ := newWSEnv(t)
	token, _, userID := newTestUserSession(t, pool, db.New(pool), "player", "user")
	ctx := context.Background()
	var teamID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','inv-blue','approved') RETURNING id`,
		eventID).Scan(&teamID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO team_members (team_id,user_id,event_id,role) VALUES ($1,$2,$3,'captain')`,
		teamID, userID, eventID); err != nil {
		t.Fatalf("insert member: %v", err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	wsURL := strings.Replace(srv.URL, "http", "ws", 1) +
		"/api/ws?event_id=" + strconv.FormatInt(eventID, 10) + "&topics=gameboxes"
	header := http.Header{"Cookie": []string{sessionCookieName + "=" + token}}
	if _, resp, err := websocket.DefaultDialer.Dial(wsURL, header); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("gameboxes dial = %v status %v", err, resp)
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
```

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run TestWS -v
```

Expected: PASS。

- [ ] **Step 2: 大屏页面测试**

`web/src/pages/screen/ScreenPage.test.tsx`：

```tsx
import { act, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/lib/api'
import type { RealtimeMessage } from '@/lib/types'
import { ScreenPage } from './ScreenPage'

vi.mock('@/lib/api', () => ({ api: vi.fn() }))

class FakeSocket {
  static instances: FakeSocket[] = []
  url: string
  onopen: (() => void) | null = null
  onmessage: ((event: { data: string }) => void) | null = null
  onclose: (() => void) | null = null
  onerror: (() => void) | null = null
  constructor(url: string) {
    this.url = url
    FakeSocket.instances.push(this)
  }
  close() {}
  emit(msg: RealtimeMessage) {
    this.onmessage?.({ data: JSON.stringify(msg) })
  }
}

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <ScreenPage />
    </QueryClientProvider>,
  )
}

describe('ScreenPage', () => {
  beforeEach(() => {
    window.history.pushState({}, '', '/screen?token=tok')
    FakeSocket.instances = []
    vi.stubGlobal('WebSocket', FakeSocket)
    vi.mocked(api).mockResolvedValue({
      event_id: 1,
      name: 'Demo CTF',
      status: 'running',
      round_duration_seconds: 300,
      topics: ['scoreboard', 'gameboxes', 'submissions', 'bulletins', 'round'],
    })
  })
  afterEach(() => {
    vi.unstubAllGlobals()
    vi.clearAllMocks()
  })

  it('renders snapshots from the websocket', async () => {
    renderPage()
    expect(await screen.findByTestId('screen')).toBeInTheDocument()
    await waitFor(() => expect(FakeSocket.instances).toHaveLength(1))
    const socket = FakeSocket.instances[0]!
    expect(socket.url).toContain('token=tok')
    act(() => {
      socket.onopen?.()
      socket.emit({
        type: 'snapshot', topic: 'scoreboard', seq: 1, at: '',
        data: {
          round_seq: 1, mode: 'fixed',
          scores: [{ team_id: 1, team_name: 'Blue', live_attack: 100, live_total: 1100, rank: 1 }],
          history: [{ round_seq: 1, team_id: 1, cumulative_total: 1100 }],
        },
      })
      socket.emit({
        type: 'snapshot', topic: 'round', seq: 1, at: '',
        data: { event_status: 'running', round: { id: 1, seq: 1, status: 'running', started_at: null, ended_at: null, paused_at: null } },
      })
      socket.emit({
        type: 'snapshot', topic: 'bulletins', seq: 1, at: '',
        data: { bulletins: [{ id: 1, title: '维护通知', body: '十分钟后开始', severity: 'warning', published_at: '' }] },
      })
    })
    expect(await screen.findByText('Blue')).toBeInTheDocument()
    expect(screen.getByText('维护通知')).toBeInTheDocument()
  })

  it('shows an error without a token', () => {
    window.history.pushState({}, '', '/screen')
    renderPage()
    expect(screen.getByText(/缺少大屏凭证/)).toBeInTheDocument()
  })
})
```

Run:

```bash
pnpm -C web test -- ScreenPage
```

Expected: PASS。

- [ ] **Step 3: README M4 章节**

在 `README.md` 增加“M4 实时与大屏”：

```markdown
## M4 实时与大屏（Plan 4A）

- WebSocket：`GET /api/ws?event_id=&topics=scoreboard,gameboxes,submissions,bulletins,round&since=&token=`
  每赛事全局递增 `seq`；先发全量 `snapshot`，`since` 仍在环形缓冲内则补发 `seq > since` 的事件。
- 大屏：`/screen?token=<events.screen_token>`，只读；`GET /api/screen/:token` 校验凭证并返回赛事元数据。
- 公告：`GET /api/events/:id/bulletins` 只返回已发布；管理端 `/api/admin/events/:id/bulletins` 支持草稿、发布、更新、删除。
- 临时榜：最新已结算累计分 + 本回合攻击分 + 本回合调整分；`fixed` 每次提交计目标分，`split` 按被攻陷靶机去重队伍均分、余数给最早提交。
- 运维总览：`GET /api/admin/events/:id/overview`（gamebox/check 状态计数、最近一分钟提交）。
- 运行边界：单实例内存 hub（无 Redis）；选手端完整 UI 与管理端实时运维台在 Plan 4B；反作弊、导出、压测与演练验收在 Plan 5。
- 有意偏差：大屏积分曲线使用原生 SVG，不引入 ECharts；规格中的 ECharts 仅作为可视化参考。
```

- [ ] **Step 4: 全量验证**

```bash
go build ./...
go vet ./...
golangci-lint run
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 -race ./...
pnpm -C web test
pnpm -C web build
pnpm -C web lint
```

Expected: 全部通过；`3-round simulation` 仍输出 6 条快照（`internal/round/three_round_test.go`）。

- [ ] **Step 5: 验收对照**

- [ ] 断线补发：`TestWSReconnectReplaysMissedEvents`、`TestWSStaleSinceFallsBackToSnapshot`、`realtime.test.ts` 的 `since=6`。
- [ ] 慢订阅者：`TestHubSlowSubscriberIsClosed`；客户端重连后收到快照。
- [ ] 主题越权：`TestWSTeamCannotSubscribeGameboxes`、`TestWSScreenTokenCanSubscribeGameboxes`。
- [ ] 公告可见性：`TestBulletins*` 的草稿/发布/删除用例。
- [ ] 临时榜 split：`TestLiveScoreSplitSharedAndRemainder`（101 分 → 51/50，重复提交不重复计分）。
- [ ] 大屏渲染：`ScreenPage.test.tsx` + 各组件测试。

- [ ] **Step 6: 提交**

```bash
git add internal/httpapi/ws_test.go web/src/pages/screen/ScreenPage.test.tsx README.md
git commit -m "test: cover M4 realtime acceptance and document operations"
```

---

## 完成定义

- 后端：`/api/ws`、`/api/screen/:token`、公告 CRUD、`/api/admin/events/:id/overview` 全部工作，测试覆盖补发、越权、公告可见性、临时榜 split。
- 前端：`/screen?token=...` 独立布局，WS 断线自动重连并按 `since` 追平，六个大屏组件渲染真实数据。
- 文档：README 的 M4 章节说明主题、重连、凭证、临时榜口径与 Plan 4B/5 的边界。
