# Shrike M2 Docker 编排 Implementation Plan (Plan 2C)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 实现 M2：为已批准队伍按靶机批量拉起 GameBox 容器、事务性分配端口、执行脚本与内置 HTTP Checker、用 Docker 完成预检冒烟、支持单实例重置与平台重启对账，并用持久化 jobs 队列保证批量操作可恢复。

**Architecture:** 在现有单 Go 进程内新增 `internal/gamebox`（Orchestrator/Runtime 接口、Docker 实现、fake、端口池、provision/reset/teardown/reconcile 服务）、`internal/checker`（脚本与内置 HTTP 执行器、并发限流）、`internal/worker`（PostgreSQL `jobs` 队列，`FOR UPDATE SKIP LOCKED`）。HTTP 层只做鉴权、入队与查询；容器创建/删除全部由 worker 执行，单实例、进程重启后继续。`preflight.Runner` 增加可选 Docker 冒烟探针，M1 的配置预检行为在未注入探针时保持不变。

**Tech Stack:** Go 1.23+、chi v5、pgx v5、sqlc v1.27、PostgreSQL 16、golang-migrate、Docker Engine API（`github.com/docker/docker` v27.2.0）、React（本计划不改前端）。

**Spec:** `docs/superpowers/specs/2026-11-28-shrike-design.md`

## Plan Series

| 计划 | 内容 |
|---|---|
| 已完成 M0 | 认证、会话、RBAC 基座、部署、CI |
| 已完成 2A | M1 后端：赛事/队伍/靶机/预检/事件 RBAC |
| 已完成 2B | M1 管理端 UI |
| **本计划 2C** | M2 Docker 编排、Checker 执行器、端口池、持久任务队列、对账、重置 |
| 3 | M3 回合/Flag/计分/提交/排行榜 |
| 4 | M4–M6 实时、大屏、安全、压测、验收 |

## Global Constraints

- Go 1.23+；module `github.com/decimo/shrike`；数据库 PostgreSQL 16；Docker Engine 24+（Linux）。
- 所有命令在仓库根目录执行；若在 worktree 中执行，把工作目录换成语 worktree 根目录。
- 所有时间 UTC，API RFC3339；响应中文文案，标识符英文。
- 容器必须满足：非特权、`CapDrop: ALL`、`no-new-privileges:true`、不使用 host 网络、不挂载 `docker.sock`、`RestartPolicy: no`。容器退出后绝不自动重启。
- 每个 `(team, target)` 最多一个 gamebox：`UNIQUE (event_id, team_id, target_id)`。
- 端口只能从 `PORT_RANGE_START..PORT_RANGE_END` 事务性分配；`port_allocations.port` 是全局唯一主键。分配失败返回明确错误，不能退化为随机端口。
- 容器 label 固定为 `awd.event`、`awd.team`、`awd.target`、`awd.gamebox`；每场赛事一个 bridge 网络 `awd-evt-<event_id>`。
- 所有批量容器操作走 `jobs` 表，handler 必须幂等；重启时先 requeue 超时 running job，再启动 worker。
- 不得在持有数据库事务时调用 Docker API（端口分配事务除外）；Docker 调用可能耗时数分钟。
- Checker 子进程：独立进程组、cwd 为临时目录、超时杀整个进程组、环境变量白名单（仅 `PATH`、`HOME`、`TMPDIR`、`AWD_*`）。
- 数据库/集成测试：`TEST_DATABASE_URL` 未设置时 `t.Skip`；统一 `go test -p 1 ./...`。Docker 集成测试需要 `TEST_DOCKER=1`，未设置时 `t.Skip`。
- 一个任务一个 Conventional Commit。
- 不在日志、审计、API 响应中输出 Flag 明文或其他队伍的 Flag。

## Review Focus

1. **Docker 不可达**：启动、预检、provision、reset 在 Docker socket 缺失/权限不足时必须返回可操作错误，并把 gamebox 置为 `error`，不能残留 `creating` 状态。测试在 Task 3/6/9/10。
2. **端口竞态与耗尽**：并发分配不能出现重复端口；端口池耗尽必须返回明确错误，不能创建无端口容器。测试在 Task 2/6。
3. **进程崩溃中途**：provision/reset 中途崩溃后，重启对账应把“容器不存在”标为 `error`、把仍在运行的标为 `running`，job 重试不能重复创建容器。测试在 Task 4/6/7/10。
4. **Checker 挂死或 fork 子进程**：超时必须杀掉整个进程组并返回 DOWN，不能留下孤儿进程，也不能让请求永久挂起。测试在 Task 5。
5. **并发重置/拉起**：同一 gamebox 的第二个 reset 必须得到 409，同一事件的 provision/teardown 必须串行，不能产生两个容器。测试在 Task 6/7/9。
6. **归档/删除与在途任务**：archive 后晚到的 provision 不能创建容器；未回收实例时 deleteEvent 必须拒绝，端口不能泄漏。测试在 Task 7/9。

---

### Task 1: M2 数据迁移与 sqlc 查询

**Files:**
- Create: `internal/store/migrations/000003_gameboxes_ports_jobs.up.sql`
- Create: `internal/store/migrations/000003_gameboxes_ports_jobs.down.sql`
- Modify: `internal/store/schema.sql`
- Create: `internal/store/queries/gameboxes.sql`
- Create: `internal/store/queries/port_allocations.sql`
- Create: `internal/store/queries/jobs.sql`
- Modify: `internal/store/queries/teams.sql`
- Modify: `internal/store/queries/targets.sql`
- Generate: `internal/store/db/*.sql.go`
- Modify: `internal/store/storetest/db.go`
- Test: `internal/store/m2_migrate_test.go`

**Interfaces:**
- Consumes: 现有 `storetest.NewDB`、迁移与 sqlc 配置。
- Produces: 表 `gameboxes`、`port_allocations`、`jobs`；sqlc 类型 `db.Gamebox`、`db.PortAllocation`、`db.Job`、`db.ListGameboxesWithNamesRow`；查询 `CreateGamebox`、`ListGameboxesWithNames`、`BeginGameboxProvision`、`BeginGameboxReset`、`SetGameboxRunning`、`SetGameboxError`、`SetGameboxStopped`、`SetGameboxRemoved`、`CountActiveGameboxesByEvent`、`AllocatePort`、`DeletePortAllocationsForGamebox`、`GetPortAllocationForGamebox`、`EnqueueJob`、`ClaimJob`、`CompleteJob`、`RetryJob`、`FailJob`、`TouchJob`、`RequeueStaleJobs`、`CancelPendingJobsForEvent`、`ListApprovedTeamsByEvent`、`ListEnabledTargetsByEvent`。

- [ ] **Step 1: 写迁移失败测试**

`internal/store/m2_migrate_test.go`：

```go
package store_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/storetest"
)

func TestM2TablesAndDefaults(t *testing.T) {
	pool := storetest.NewDB(t)
	ctx := context.Background()

	for _, table := range []string{"gameboxes", "port_allocations", "jobs"} {
		var exists bool
		if err := pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema='public' AND table_name=$1)`,
			table).Scan(&exists); err != nil {
			t.Fatalf("query %s: %v", table, err)
		}
		if !exists {
			t.Fatalf("table %s missing", table)
		}
	}

	var eventID, teamID, targetID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name, screen_token) VALUES ('m2', 'tok') RETURNING id`).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id, name, invite_code) VALUES ($1, 'Blue', 'inv-blue') RETURNING id`,
		eventID).Scan(&teamID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id, name, image, internal_port) VALUES ($1, 'web', 'nginx:latest', 80) RETURNING id`,
		eventID).Scan(&targetID); err != nil {
		t.Fatalf("insert target: %v", err)
	}

	var status string
	var hostPort pgtype.Int4
	if err := pool.QueryRow(ctx,
		`INSERT INTO gameboxes (event_id, team_id, target_id) VALUES ($1,$2,$3) RETURNING status, host_port`,
		eventID, teamID, targetID).Scan(&status, &hostPort); err != nil {
		t.Fatalf("insert gamebox: %v", err)
	}
	if status != "pending" || hostPort.Valid {
		t.Fatalf("gamebox defaults = %q/%v, want pending/null", status, hostPort)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO gameboxes (event_id, team_id, target_id) VALUES ($1,$2,$3)`,
		eventID, teamID, targetID); err == nil {
		t.Fatalf("duplicate gamebox should violate unique(event_id,team_id,target_id)")
	}

	if _, err := pool.Exec(ctx,
		`INSERT INTO port_allocations (port, event_id, gamebox_id) VALUES (45555, $1, NULL)`, eventID); err != nil {
		t.Fatalf("insert port allocation: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO port_allocations (port, event_id, gamebox_id) VALUES (45555, $1, NULL)`, eventID); err == nil {
		t.Fatalf("duplicate port should violate primary key")
	}

	var jobStatus string
	var attempts int32
	if err := pool.QueryRow(ctx,
		`INSERT INTO jobs (kind, payload) VALUES ('test', '{}'::jsonb) RETURNING status, attempts`).
		Scan(&jobStatus, &attempts); err != nil {
		t.Fatalf("insert job: %v", err)
	}
	if jobStatus != "pending" || attempts != 0 {
		t.Fatalf("job defaults = %q/%d, want pending/0", jobStatus, attempts)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/store -run TestM2Tables -v
```

Expected: FAIL（`table gameboxes missing`）。

- [ ] **Step 3: 写 up/down 迁移**

`internal/store/migrations/000003_gameboxes_ports_jobs.up.sql`：

```sql
CREATE TABLE gameboxes (
    id                      BIGSERIAL PRIMARY KEY,
    event_id                BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    team_id                 BIGINT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    target_id               BIGINT NOT NULL REFERENCES targets(id) ON DELETE CASCADE,
    container_id            TEXT,
    host_port               INTEGER CHECK (host_port BETWEEN 1 AND 65535),
    status                  TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending','creating','running','stopped','error','removed')),
    current_flag_ciphertext BYTEA,
    current_flag_hash       BYTEA,
    current_flag_round      BIGINT,
    last_error              TEXT NOT NULL DEFAULT '',
    created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (event_id, team_id, target_id)
);
CREATE INDEX gameboxes_event_status_idx ON gameboxes (event_id, status);
CREATE INDEX gameboxes_team_idx ON gameboxes (team_id);
CREATE INDEX gameboxes_target_idx ON gameboxes (target_id);

CREATE TABLE port_allocations (
    port       INTEGER PRIMARY KEY CHECK (port BETWEEN 1 AND 65535),
    event_id   BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    gamebox_id BIGINT REFERENCES gameboxes(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX port_allocations_event_idx ON port_allocations (event_id);
CREATE INDEX port_allocations_gamebox_idx ON port_allocations (gamebox_id);

CREATE TABLE jobs (
    id           BIGSERIAL PRIMARY KEY,
    kind         TEXT NOT NULL,
    payload      JSONB NOT NULL DEFAULT '{}'::jsonb,
    run_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    status       TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending','running','done','failed','canceled')),
    attempts     INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 3,
    locked_by    TEXT,
    locked_at    TIMESTAMPTZ,
    last_error   TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX jobs_claim_idx ON jobs (run_at, id) WHERE status = 'pending';
```

`internal/store/migrations/000003_gameboxes_ports_jobs.down.sql`：

```sql
DROP TABLE IF EXISTS jobs;
DROP TABLE IF EXISTS port_allocations;
DROP TABLE IF EXISTS gameboxes;
```

- [ ] **Step 4: 同步 schema.sql 并新增查询**

在 `internal/store/schema.sql` 末尾追加与 up 迁移完全相同的三个 `CREATE TABLE`（列、默认值、CHECK、唯一约束一致；索引不写）。

`internal/store/queries/teams.sql` 追加：

```sql
-- name: ListApprovedTeamsByEvent :many
SELECT * FROM teams WHERE event_id=$1 AND status='approved' ORDER BY name;
```

`internal/store/queries/targets.sql` 追加：

```sql
-- name: ListEnabledTargetsByEvent :many
SELECT * FROM targets WHERE event_id=$1 AND enabled=true ORDER BY order_index, id;
```

`internal/store/queries/gameboxes.sql`：

```sql
-- name: CreateGamebox :one
INSERT INTO gameboxes (event_id, team_id, target_id, status)
VALUES ($1, $2, $3, 'pending')
ON CONFLICT (event_id, team_id, target_id) DO UPDATE SET updated_at = now()
RETURNING *;

-- name: GetGamebox :one
SELECT * FROM gameboxes WHERE id=$1;

-- name: ListGameboxesByEvent :many
SELECT * FROM gameboxes WHERE event_id=$1 AND status <> 'removed' ORDER BY id;

-- name: ListGameboxesWithContainersByEvent :many
SELECT * FROM gameboxes
WHERE event_id=$1 AND container_id IS NOT NULL AND status <> 'removed'
ORDER BY id;

-- name: ListGameboxesWithNames :many
SELECT g.id, g.event_id, g.team_id, g.target_id, g.container_id, g.host_port, g.status,
       g.last_error, g.created_at, g.updated_at,
       t.name AS team_name, tg.name AS target_name, tg.internal_port
FROM gameboxes g
JOIN teams t ON t.id=g.team_id
JOIN targets tg ON tg.id=g.target_id
WHERE g.event_id=$1 AND g.status <> 'removed'
ORDER BY t.name, tg.order_index, tg.id;

-- name: BeginGameboxProvision :one
UPDATE gameboxes SET status='creating', last_error='', updated_at=now()
WHERE id=$1 AND status IN ('pending','error')
RETURNING *;

-- name: BeginGameboxReset :one
UPDATE gameboxes SET status='creating', last_error='', updated_at=now()
WHERE id=$1 AND status IN ('pending','running','stopped','error')
RETURNING *;

-- name: SetGameboxRunning :exec
UPDATE gameboxes
SET status='running', container_id=sqlc.arg(container_id)::text,
    host_port=sqlc.arg(host_port)::int, last_error='', updated_at=now()
WHERE id=$1;

-- name: SetGameboxError :exec
UPDATE gameboxes SET status='error', last_error=$2, updated_at=now() WHERE id=$1;

-- name: SetGameboxStopped :exec
UPDATE gameboxes
SET status='stopped', container_id=sqlc.arg(container_id)::text, updated_at=now()
WHERE id=$1;

-- name: SetGameboxRemoved :exec
UPDATE gameboxes
SET status='removed', container_id=NULL, host_port=NULL, updated_at=now()
WHERE id=$1;

-- name: CountActiveGameboxesByEvent :one
SELECT count(*) FROM gameboxes WHERE event_id=$1 AND status <> 'removed';
```

`internal/store/queries/port_allocations.sql`：

```sql
-- name: AllocatePort :one
INSERT INTO port_allocations (port, event_id, gamebox_id)
SELECT p, sqlc.arg(event_id), sqlc.arg(gamebox_id)
FROM generate_series(sqlc.arg(start_port)::int, sqlc.arg(end_port)::int) AS p
WHERE NOT EXISTS (SELECT 1 FROM port_allocations pa WHERE pa.port = p)
ORDER BY p
LIMIT 1
ON CONFLICT (port) DO NOTHING
RETURNING port;

-- name: GetPortAllocationForGamebox :many
SELECT * FROM port_allocations WHERE gamebox_id = sqlc.arg(gamebox_id)::bigint;

-- name: DeletePortAllocationsForGamebox :exec
DELETE FROM port_allocations WHERE gamebox_id = sqlc.arg(gamebox_id)::bigint;

-- name: CountPortAllocationsByEvent :one
SELECT count(*) FROM port_allocations WHERE event_id=$1;
```

`GetPortAllocationForGamebox` 用 `:many` 而不是 `:one`，因为对账修复期间一个实例可能短暂对应多个端口；调用方取第一条并清理其余。

`internal/store/queries/jobs.sql`：

```sql
-- name: EnqueueJob :one
INSERT INTO jobs (kind, payload, run_at, max_attempts)
VALUES ($1, $2, $3, $4) RETURNING *;

-- name: GetJob :one
SELECT * FROM jobs WHERE id=$1;

-- name: ClaimJob :one
UPDATE jobs SET status='running', locked_by=$1, locked_at=now(),
    attempts=attempts+1, updated_at=now()
WHERE id = (
    SELECT id FROM jobs
    WHERE status='pending' AND run_at <= now()
    ORDER BY run_at, id
    FOR UPDATE SKIP LOCKED
    LIMIT 1
)
RETURNING *;

-- name: CompleteJob :exec
UPDATE jobs SET status='done', locked_by=NULL, locked_at=NULL, last_error='', updated_at=now()
WHERE id=$1;

-- name: RetryJob :exec
UPDATE jobs SET status='pending', locked_by=NULL, locked_at=NULL, last_error=$2,
    run_at = now() + sqlc.arg(delay_seconds)::int * interval '1 second', updated_at=now()
WHERE id=$1;

-- name: FailJob :exec
UPDATE jobs SET status='failed', locked_by=NULL, locked_at=NULL, last_error=$2, updated_at=now()
WHERE id=$1;

-- name: TouchJob :exec
UPDATE jobs SET locked_at=now() WHERE id=$1 AND status='running';

-- name: RequeueStaleJobs :execrows
UPDATE jobs SET status='pending', locked_by=NULL, locked_at=NULL, updated_at=now()
WHERE status='running' AND locked_at < now() - sqlc.arg(stale_seconds)::int * interval '1 second';

-- name: CancelPendingJobsForEvent :execrows
UPDATE jobs SET status='canceled', updated_at=now()
WHERE status='pending' AND kind LIKE 'gamebox.%'
  AND (payload->>'event_id')::bigint = sqlc.arg(event_id)::bigint;
```

- [ ] **Step 5: 修改 storetest 清表列表**

`internal/store/storetest/db.go` 的 `truncate` 改为：

```go
func truncate(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		`TRUNCATE jobs, port_allocations, gameboxes, event_staff, team_members, targets, teams, events,
		         sessions, audit_logs, users, settings RESTART IDENTITY CASCADE;
		 INSERT INTO settings (key, value) VALUES ('allow_public_signup', 'true'::jsonb);`)
	if err != nil {
		t.Fatalf("truncate: %v", err)
	}
}
```

- [ ] **Step 6: 生成并运行测试**

Run:

```bash
make generate
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/store -run TestM2Tables -v
go build ./...
```

Expected: PASS；`sqlc generate` 无错误，`db.Gamebox`/`db.Job` 生成。

- [ ] **Step 7: 提交**

```bash
git add internal/store
git commit -m "feat: add M2 gamebox, port and job schema"
```

---

### Task 2: 事务性端口池

**Files:**
- Create: `internal/gamebox/portpool.go`
- Test: `internal/gamebox/portpool_test.go`

**Interfaces:**
- Consumes: `db.AllocatePort`、`db.DeletePortAllocationsForGamebox`、`pgx.Tx`。
- Produces: `gamebox.PortPool{Start, End int32; MaxAttempts int}`、`PortPool.Allocate(ctx, tx, eventID, gameboxID) (int32, error)`、`PortPool.Release(ctx, tx, gameboxID) error`、`PortFree(port int32) bool`、`ErrPortsExhausted`。

- [ ] **Step 1: 写端口分配测试**

`internal/gamebox/portpool_test.go`：

```go
package gamebox

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/store/storetest"
)

func m2SeedEventTarget(t *testing.T, pool *pgxpool.Pool) (eventID, targetID int64) {
	t.Helper()
	ctx := context.Background()
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name, screen_token) VALUES ('ports', 'tok') RETURNING id`).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id, name, image, internal_port) VALUES ($1, 'web', 'nginx:latest', 80) RETURNING id`,
		eventID).Scan(&targetID); err != nil {
		t.Fatalf("insert target: %v", err)
	}
	return eventID, targetID
}

func m2SeedGamebox(t *testing.T, pool *pgxpool.Pool, eventID, targetID int64, team string) int64 {
	t.Helper()
	ctx := context.Background()
	var teamID, gameboxID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id, name, invite_code, status) VALUES ($1,$2,$3,'approved') RETURNING id`,
		eventID, team, "inv-"+team).Scan(&teamID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO gameboxes (event_id, team_id, target_id) VALUES ($1,$2,$3) RETURNING id`,
		eventID, teamID, targetID).Scan(&gameboxID); err != nil {
		t.Fatalf("insert gamebox: %v", err)
	}
	return gameboxID
}

func testAllocate(pool *pgxpool.Pool, p PortPool, eventID, gameboxID int64) (int32, error) {
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	port, err := p.Allocate(ctx, tx, eventID, gameboxID)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return port, nil
}

func TestPortPoolAllocatesSequentiallyAndReusesReleasedPort(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, targetID := m2SeedEventTarget(t, pool)
	p := PortPool{Start: 45600, End: 45602}
	ids := []int64{
		m2SeedGamebox(t, pool, eventID, targetID, "a"),
		m2SeedGamebox(t, pool, eventID, targetID, "b"),
		m2SeedGamebox(t, pool, eventID, targetID, "c"),
		m2SeedGamebox(t, pool, eventID, targetID, "d"),
	}
	for i, want := range []int32{45600, 45601, 45602} {
		got, err := testAllocate(pool, p, eventID, ids[i])
		if err != nil {
			t.Fatalf("allocate %d: %v", i, err)
		}
		if got != want {
			t.Fatalf("port %d = %d, want %d", i, got, want)
		}
	}
	if _, err := testAllocate(pool, p, eventID, ids[3]); !errors.Is(err, ErrPortsExhausted) {
		t.Fatalf("exhausted allocation error = %v, want ErrPortsExhausted", err)
	}

	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin release: %v", err)
	}
	if err := p.Release(ctx, tx, ids[1]); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit release: %v", err)
	}
	got, err := testAllocate(pool, p, eventID, ids[3])
	if err != nil {
		t.Fatalf("reallocate: %v", err)
	}
	if got != 45601 {
		t.Fatalf("reallocated port = %d, want 45601", got)
	}
}

func TestPortPoolConcurrentAllocationsAreUnique(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, targetID := m2SeedEventTarget(t, pool)
	const n = 8
	ids := make([]int64, n)
	for i := 0; i < n; i++ {
		ids[i] = m2SeedGamebox(t, pool, eventID, targetID, "team-"+string(rune('a'+i)))
	}
	p := PortPool{Start: 45700, End: 45707}
	ports := make(chan int32, n)
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			port, err := testAllocate(pool, p, eventID, id)
			if err != nil {
				errs <- err
				return
			}
			ports <- port
		}(ids[i])
	}
	wg.Wait()
	close(errs)
	close(ports)
	for err := range errs {
		t.Fatalf("concurrent allocate: %v", err)
	}
	seen := map[int32]bool{}
	for port := range ports {
		if seen[port] {
			t.Fatalf("duplicate port %d", port)
		}
		seen[port] = true
	}
	if len(seen) != n {
		t.Fatalf("allocated %d ports, want %d", len(seen), n)
	}
	for port := range seen {
		var owner int64
		if err := pool.QueryRow(context.Background(),
			`SELECT gamebox_id FROM port_allocations WHERE port=$1`, port).Scan(&owner); err != nil {
			t.Fatalf("load owner for %d: %v", port, err)
		}
		if owner == 0 {
			t.Fatalf("port %d has no gamebox owner", port)
		}
	}
}

func TestPortPoolRejectsInvalidGamebox(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := m2SeedEventTarget(t, pool)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := (PortPool{Start: 45800, End: 45801}).Allocate(ctx, tx, eventID, 0); err == nil {
		t.Fatalf("allocation without gamebox id should fail")
	}
}

func TestPortFree(t *testing.T) {
	if !PortFree(45999) {
		t.Skip("45999 is occupied on this host; skipping port-free assertion")
	}
	ln, err := net.Listen("tcp", "0.0.0.0:45999")
	if err != nil {
		t.Skipf("cannot bind 45999: %v", err)
	}
	defer ln.Close()
	if PortFree(45999) {
		t.Fatalf("bound port reported free")
	}
}
```

`portpool_test.go` 需要额外 import `net`。

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/gamebox -run TestPortPool -v
```

Expected: FAIL（`PortPool` 未定义）。

- [ ] **Step 3: 实现端口池**

`internal/gamebox/portpool.go`：

```go
package gamebox

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
)

var ErrPortsExhausted = errors.New("gamebox: 端口池已耗尽")

// PortPool allocates host ports from a fixed inclusive range. Allocation is a
// single INSERT ... SELECT ... ON CONFLICT DO NOTHING, so two concurrent
// transactions can never hold the same port; the loser retries from the
// beginning of the range.
type PortPool struct {
	Start       int32
	End         int32
	MaxAttempts int
}

func (p PortPool) Allocate(ctx context.Context, tx pgx.Tx, eventID, gameboxID int64) (int32, error) {
	if gameboxID <= 0 {
		return 0, errors.New("gamebox: 端口分配需要有效实例 ID")
	}
	start, end := p.Start, p.End
	if start == 0 {
		start = 20000
		end = 30000
	}
	if start < 1024 || end > 65535 || start > end {
		return 0, fmt.Errorf("gamebox: 端口池范围无效 %d-%d", start, end)
	}
	attempts := p.MaxAttempts
	if attempts <= 0 {
		attempts = 50
	}
	q := db.New(tx)
	for i := 0; i < attempts; i++ {
		port, err := q.AllocatePort(ctx, db.AllocatePortParams{
			EventID:   eventID,
			GameboxID: pgtype.Int8{Int64: gameboxID, Valid: true},
			StartPort: start,
			EndPort:   end,
		})
		switch {
		case err == nil:
			return port, nil
		case errors.Is(err, pgx.ErrNoRows):
			continue
		default:
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				continue
			}
			return 0, err
		}
	}
	return 0, fmt.Errorf("%w: %d-%d", ErrPortsExhausted, start, end)
}

func (p PortPool) Release(ctx context.Context, tx pgx.Tx, gameboxID int64) error {
	return db.New(tx).DeletePortAllocationsForGamebox(ctx, gameboxID)
}

// PortFree reports whether the current process can bind the port. When the
// platform runs in a container this checks the container's network namespace,
// not the host, so it is only a hint: Docker's create error is authoritative
// and callers reallocate once on a port conflict.
func PortFree(port int32) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}
```

- [ ] **Step 4: 运行测试确认通过**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/gamebox -run TestPortPool -v
```

Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/gamebox
git commit -m "feat: add transactional host port pool"
```

---

### Task 3: Orchestrator 契约、fake 与 Docker 实现

**Files:**
- Create: `internal/gamebox/orchestrator.go`
- Create: `internal/gamebox/fake.go`
- Create: `internal/gamebox/docker.go`
- Modify: `go.mod`, `go.sum`
- Test: `internal/gamebox/fake_test.go`
- Test: `internal/gamebox/docker_integration_test.go`

**Interfaces:**
- Consumes: 无（仅 Docker Engine HTTP API）。
- Produces:
  - `gamebox.Spec`（`GameboxID/EventID/TeamID/TargetID int64`、`Image string`、`InternalPort/HostPort int32`、`Env map[string]string`、`CPULimit float64`、`MemoryMB/PIDsLimit int64`、`NetworkName string`、`Name string`、`Command []string`、`Preflight bool`）
  - `gamebox.Handle{ContainerID string; InternalPort int32; HostPort int32}`
  - `gamebox.State{ContainerID string; Running bool; Status string; ExitCode int; HostPort int32}`
  - `gamebox.ContainerRef{ID string; Names []string; State string}`
  - `gamebox.Orchestrator`：`Create`、`Reset`、`Stop`、`Remove`、`Inspect`
  - `gamebox.Runtime`：`Orchestrator` + `EnsureImage`、`EnsureNetwork`、`RemoveNetwork`、`WriteFile`、`ListEventContainers`、`Logs`
  - `gamebox.ErrNotFound`
  - `gamebox.NewDockerRuntime() (*DockerRuntime, error)`、`(*DockerRuntime).Ping(ctx) error`、`(*DockerRuntime).Close() error`
  - `gamebox.NewFake() *Fake`

**实现说明：** 设计文档中的 `Orchestrator.Reset(ctx, handle)` 不足以重建容器（重置需要镜像、端口和资源限制来重建）。本计划把签名定为 `Reset(ctx, handle, spec)`，并在 `orchestrator.go` 注释中记录原因；其余五个方法与设计文档一致。

- [ ] **Step 1: 写 fake 行为测试**

`internal/gamebox/fake_test.go`：

```go
package gamebox

import (
	"context"
	"errors"
	"testing"
)

func testSpec() Spec {
	return Spec{
		GameboxID: 1, EventID: 10, TeamID: 20, TargetID: 30,
		Image: "nginx:latest", InternalPort: 80, HostPort: 46000,
		Env: map[string]string{"A": "b"}, CPULimit: 1, MemoryMB: 512, PIDsLimit: 256,
		NetworkName: "awd-evt-10",
	}
}

func TestFakeLifecycle(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	network, err := f.EnsureNetwork(ctx, 10)
	if err != nil || network == "" {
		t.Fatalf("EnsureNetwork = %q, %v", network, err)
	}
	if _, err := f.EnsureImage(ctx, "nginx:latest"); err != nil {
		t.Fatalf("EnsureImage: %v", err)
	}
	h, err := f.Create(ctx, testSpec())
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if h.ContainerID == "" || h.HostPort != 46000 {
		t.Fatalf("handle = %+v", h)
	}
	st, err := f.Inspect(ctx, h)
	if err != nil || !st.Running || st.Status != "running" {
		t.Fatalf("Inspect = %+v, %v", st, err)
	}
	if err := f.Stop(ctx, h); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	st, err = f.Inspect(ctx, h)
	if err != nil || st.Running {
		t.Fatalf("Inspect after stop = %+v, %v", st, err)
	}
	if err := f.Remove(ctx, h); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := f.Inspect(ctx, h); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Inspect after remove error = %v, want ErrNotFound", err)
	}
}

func TestFakeResetReplacesContainerAndReusesPort(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	spec := testSpec()
	h, err := f.Create(ctx, spec)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	next, err := f.Reset(ctx, h, spec)
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if next.ContainerID == h.ContainerID {
		t.Fatalf("Reset reused container id %q", h.ContainerID)
	}
	if next.HostPort != spec.HostPort {
		t.Fatalf("Reset port = %d, want %d", next.HostPort, spec.HostPort)
	}
	if _, err := f.Inspect(ctx, h); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old container still inspectable: %v", err)
	}
}

func TestFakeCreateAndImageFailures(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	f.CreateErr = errors.New("docker down")
	if _, err := f.Create(ctx, testSpec()); err == nil {
		t.Fatalf("Create should fail")
	}
	f.CreateErr = nil
	f.ImageErr = errors.New("pull denied")
	if _, err := f.EnsureImage(ctx, "private:latest"); err == nil {
		t.Fatalf("EnsureImage should fail")
	}
}

func TestFakeWriteFileAndList(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	spec := testSpec()
	h, err := f.Create(ctx, spec)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := f.WriteFile(ctx, h, "/flag", []byte("flag{test}")); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if got := string(f.File(h.ContainerID, "/flag")); got != "flag{test}" {
		t.Fatalf("file = %q", got)
	}
	list, err := f.ListEventContainers(ctx, 10)
	if err != nil || len(list) != 1 || list[0].ID != h.ContainerID {
		t.Fatalf("ListEventContainers = %+v, %v", list, err)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
go test ./internal/gamebox -run TestFake -v
```

Expected: FAIL（`Spec`/`NewFake` 未定义）。

- [ ] **Step 3: 实现契约与 fake**

`internal/gamebox/orchestrator.go`：

```go
package gamebox

import (
	"context"
	"errors"
	"fmt"
)

var ErrNotFound = errors.New("gamebox: 容器不存在")

type Spec struct {
	GameboxID    int64
	EventID      int64
	TeamID       int64
	TargetID     int64
	Image        string
	InternalPort int32
	HostPort     int32 // 0 means Docker-assigned; used by preflight
	Env          map[string]string
	CPULimit     float64
	MemoryMB     int64
	PIDsLimit    int64
	NetworkName  string
	Name         string
	Command      []string
	Preflight    bool
}

func (s Spec) ContainerName() string {
	if s.Name != "" {
		return s.Name
	}
	return fmt.Sprintf("awd-evt-%d-t%d-tg%d", s.EventID, s.TeamID, s.TargetID)
}

func (s Spec) Labels() map[string]string {
	labels := map[string]string{
		"awd.event":  fmt.Sprintf("%d", s.EventID),
		"awd.team":   fmt.Sprintf("%d", s.TeamID),
		"awd.target": fmt.Sprintf("%d", s.TargetID),
	}
	if s.GameboxID > 0 {
		labels["awd.gamebox"] = fmt.Sprintf("%d", s.GameboxID)
	}
	if s.Preflight {
		labels["awd.preflight"] = "true"
	}
	return labels
}

type Handle struct {
	ContainerID  string
	InternalPort int32
	HostPort     int32
}

type State struct {
	ContainerID string
	Running     bool
	Status      string
	ExitCode    int
	HostPort    int32
}

type ContainerRef struct {
	ID    string
	Name  string
	State string
}

// Orchestrator is the design-spec contract. Reset takes Spec because a real
// reset recreates the container (image, port, limits); restarting the old
// container would not undo a compromise.
type Orchestrator interface {
	Create(ctx context.Context, spec Spec) (Handle, error)
	Reset(ctx context.Context, handle Handle, spec Spec) (Handle, error)
	Stop(ctx context.Context, handle Handle) error
	Remove(ctx context.Context, handle Handle) error
	Inspect(ctx context.Context, handle Handle) (State, error)
}

type Runtime interface {
	Orchestrator
	EnsureImage(ctx context.Context, image string) (digest string, err error)
	EnsureNetwork(ctx context.Context, eventID int64) (name string, err error)
	RemoveNetwork(ctx context.Context, eventID int64) error
	WriteFile(ctx context.Context, handle Handle, path string, content []byte) error
	ListEventContainers(ctx context.Context, eventID int64) ([]ContainerRef, error)
	Logs(ctx context.Context, handle Handle, tail int) (string, error)
}
```

`internal/gamebox/fake.go`：

```go
package gamebox

import (
	"context"
	"fmt"
	"sync"
)

type Fake struct {
	mu         sync.Mutex
	next       int
	images     map[string]string
	networks   map[int64]string
	boxes      map[string]State
	specs      map[string]Spec
	files      map[string]map[string][]byte
	CreateErr  error
	ImageErr   error
	NetworkErr error
	CreateCall int
}

func NewFake() *Fake {
	return &Fake{
		images:   map[string]string{},
		networks: map[int64]string{},
		boxes:    map[string]State{},
		specs:    map[string]Spec{},
		files:    map[string]map[string][]byte{},
	}
}

func (f *Fake) EnsureImage(_ context.Context, image string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ImageErr != nil {
		return "", f.ImageErr
	}
	if digest, ok := f.images[image]; ok {
		return digest, nil
	}
	digest := "sha256:fake-" + image
	f.images[image] = digest
	return digest, nil
}

func (f *Fake) EnsureNetwork(_ context.Context, eventID int64) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.NetworkErr != nil {
		return "", f.NetworkErr
	}
	name := fmt.Sprintf("awd-evt-%d", eventID)
	f.networks[eventID] = name
	return name, nil
}

func (f *Fake) RemoveNetwork(_ context.Context, eventID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.networks, eventID)
	return nil
}

func (f *Fake) Create(_ context.Context, spec Spec) (Handle, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.CreateErr != nil {
		return Handle{}, f.CreateErr
	}
	f.next++
	f.CreateCall++
	id := fmt.Sprintf("fake-%d", f.next)
	hostPort := spec.HostPort
	if hostPort == 0 {
		hostPort = int32(40000 + f.next)
	}
	f.boxes[id] = State{ContainerID: id, Running: true, Status: "running", HostPort: hostPort}
	f.specs[id] = spec
	return Handle{ContainerID: id, InternalPort: spec.InternalPort, HostPort: hostPort}, nil
}

func (f *Fake) Reset(ctx context.Context, handle Handle, spec Spec) (Handle, error) {
	if _, err := f.Inspect(ctx, handle); err != nil {
		return Handle{}, err
	}
	if err := f.Remove(ctx, handle); err != nil {
		return Handle{}, err
	}
	return f.Create(ctx, spec)
}

func (f *Fake) Stop(_ context.Context, handle Handle) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, ok := f.boxes[handle.ContainerID]
	if !ok {
		return ErrNotFound
	}
	st.Running = false
	st.Status = "exited"
	f.boxes[handle.ContainerID] = st
	return nil
}

func (f *Fake) Remove(_ context.Context, handle Handle) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.boxes[handle.ContainerID]; !ok {
		return ErrNotFound
	}
	delete(f.boxes, handle.ContainerID)
	delete(f.specs, handle.ContainerID)
	delete(f.files, handle.ContainerID)
	return nil
}

func (f *Fake) Inspect(_ context.Context, handle Handle) (State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, ok := f.boxes[handle.ContainerID]
	if !ok {
		return State{}, ErrNotFound
	}
	return st, nil
}

func (f *Fake) WriteFile(_ context.Context, handle Handle, path string, content []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.boxes[handle.ContainerID]; !ok {
		return ErrNotFound
	}
	if f.files[handle.ContainerID] == nil {
		f.files[handle.ContainerID] = map[string][]byte{}
	}
	cp := append([]byte(nil), content...)
	f.files[handle.ContainerID][path] = cp
	return nil
}

func (f *Fake) ListEventContainers(_ context.Context, eventID int64) ([]ContainerRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ContainerRef
	for id, st := range f.boxes {
		spec, ok := f.specs[id]
		if !ok || spec.EventID != eventID {
			continue
		}
		out = append(out, ContainerRef{ID: id, Name: spec.ContainerName(), State: st.Status})
	}
	return out, nil
}

func (f *Fake) Logs(_ context.Context, _ Handle, _ int) (string, error) {
	return "", nil
}

func (f *Fake) File(containerID, path string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]byte(nil), f.files[containerID][path]...)
}

func (f *Fake) SetHostPort(containerID string, port int32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, ok := f.boxes[containerID]
	if !ok {
		return ErrNotFound
	}
	st.HostPort = port
	f.boxes[containerID] = st
	return nil
}

func (f *Fake) RemoveContainer(containerID string) error {
	return f.Remove(context.Background(), Handle{ContainerID: containerID})
}

func (f *Fake) CreateCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.CreateCall
}

var _ Runtime = (*Fake)(nil)
```

- [ ] **Step 4: 加 Docker SDK 依赖**

Run:

```bash
go get github.com/docker/docker@v27.2.0+incompatible
go get github.com/docker/go-connections@v0.5.0
go mod tidy
```

Expected: `go.mod` 出现 `github.com/docker/docker v27.2.0+incompatible` 与 `github.com/docker/go-connections v0.5.0`。

- [ ] **Step 5: 实现 Docker Runtime**

`internal/gamebox/docker.go`：

```go
package gamebox

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/docker/go-connections/nat"
)

type DockerRuntime struct {
	cli *client.Client
}

func NewDockerRuntime() (*DockerRuntime, error) {
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, err
	}
	return &DockerRuntime{cli: cli}, nil
}

func (d *DockerRuntime) Close() error { return d.cli.Close() }

func (d *DockerRuntime) Ping(ctx context.Context) error {
	_, err := d.cli.Ping(ctx)
	return err
}

func (d *DockerRuntime) EnsureImage(ctx context.Context, name string) (string, error) {
	info, _, err := d.cli.ImageInspectWithRaw(ctx, name)
	if err == nil {
		return info.ID, nil
	}
	if !client.IsErrNotFound(err) {
		return "", err
	}
	rc, err := d.cli.ImagePull(ctx, name, image.PullOptions{})
	if err != nil {
		return "", err
	}
	defer rc.Close()
	// Draining the pull stream is required for the pull to finish. A registry
	// error is surfaced by the follow-up inspect, not by io.Copy.
	_, _ = io.Copy(io.Discard, rc)
	info, _, err = d.cli.ImageInspectWithRaw(ctx, name)
	if err != nil {
		return "", fmt.Errorf("拉取镜像 %s 失败: %w", name, err)
	}
	return info.ID, nil
}

func eventNetworkName(eventID int64) string {
	return fmt.Sprintf("awd-evt-%d", eventID)
}

func (d *DockerRuntime) EnsureNetwork(ctx context.Context, eventID int64) (string, error) {
	name := eventNetworkName(eventID)
	if _, err := d.cli.NetworkInspect(ctx, name, network.InspectOptions{}); err == nil {
		return name, nil
	} else if !client.IsErrNotFound(err) {
		return "", err
	}
	if _, err := d.cli.NetworkCreate(ctx, name, network.CreateOptions{
		Driver: "bridge",
		Labels: map[string]string{"awd.event": strconv.FormatInt(eventID, 10)},
	}); err != nil {
		// A concurrent ensure may have created it.
		if _, inspectErr := d.cli.NetworkInspect(ctx, name, network.InspectOptions{}); inspectErr == nil {
			return name, nil
		}
		return "", err
	}
	return name, nil
}

func (d *DockerRuntime) RemoveNetwork(ctx context.Context, eventID int64) error {
	err := d.cli.NetworkRemove(ctx, eventNetworkName(eventID))
	if client.IsErrNotFound(err) {
		return nil
	}
	return err
}

func (d *DockerRuntime) Create(ctx context.Context, spec Spec) (Handle, error) {
	port := nat.Port(fmt.Sprintf("%d/tcp", spec.InternalPort))
	hostPort := ""
	if spec.HostPort > 0 {
		hostPort = strconv.Itoa(int(spec.HostPort))
	}
	pids := spec.PIDsLimit
	cfg := &container.Config{
		Image:        spec.Image,
		Env:          envSlice(spec.Env),
		Labels:       spec.Labels(),
		ExposedPorts: nat.PortSet{port: struct{}{}},
	}
	if len(spec.Command) > 0 {
		cfg.Cmd = spec.Command
	}
	hostCfg := &container.HostConfig{
		PortBindings: nat.PortMap{
			port: []nat.PortBinding{{HostIP: "0.0.0.0", HostPort: hostPort}},
		},
		NetworkMode:   container.NetworkMode(spec.NetworkName),
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled},
		SecurityOpt:   []string{"no-new-privileges:true"},
		CapDrop:       []string{"ALL"},
		Resources: container.Resources{
			NanoCPUs:  int64(math.Round(spec.CPULimit * 1e9)),
			Memory:    spec.MemoryMB << 20,
			PidsLimit: &pids,
		},
	}
	resp, err := d.cli.ContainerCreate(ctx, cfg, hostCfg, nil, nil, spec.ContainerName())
	if err != nil {
		return Handle{}, err
	}
	if err := d.cli.ContainerStart(ctx, resp.ID, container.StartOptions{}); err != nil {
		_ = d.cli.ContainerRemove(ctx, resp.ID, container.RemoveOptions{Force: true, RemoveVolumes: true})
		return Handle{}, err
	}
	handle := Handle{ContainerID: resp.ID, InternalPort: spec.InternalPort, HostPort: spec.HostPort}
	if spec.HostPort == 0 {
		st, err := d.Inspect(ctx, handle)
		if err != nil {
			return handle, err
		}
		handle.HostPort = st.HostPort
	}
	return handle, nil
}

func (d *DockerRuntime) Reset(ctx context.Context, handle Handle, spec Spec) (Handle, error) {
	if err := d.Remove(ctx, handle); err != nil && !errors.Is(err, ErrNotFound) {
		return Handle{}, err
	}
	return d.Create(ctx, spec)
}

func (d *DockerRuntime) Stop(ctx context.Context, handle Handle) error {
	timeout := 10
	err := d.cli.ContainerStop(ctx, handle.ContainerID, container.StopOptions{Timeout: &timeout})
	if client.IsErrNotFound(err) {
		return ErrNotFound
	}
	return err
}

func (d *DockerRuntime) Remove(ctx context.Context, handle Handle) error {
	err := d.cli.ContainerRemove(ctx, handle.ContainerID, container.RemoveOptions{
		Force: true, RemoveVolumes: true,
	})
	if client.IsErrNotFound(err) {
		return ErrNotFound
	}
	return err
}

func (d *DockerRuntime) Inspect(ctx context.Context, handle Handle) (State, error) {
	info, err := d.cli.ContainerInspect(ctx, handle.ContainerID)
	if err != nil {
		if client.IsErrNotFound(err) {
			return State{}, ErrNotFound
		}
		return State{}, err
	}
	st := State{ContainerID: info.ID}
	if info.State != nil {
		st.Running = info.State.Running
		st.Status = info.State.Status
		st.ExitCode = info.State.ExitCode
	}
	if handle.InternalPort > 0 && info.NetworkSettings != nil {
		port := nat.Port(fmt.Sprintf("%d/tcp", handle.InternalPort))
		if bindings := info.NetworkSettings.Ports[port]; len(bindings) > 0 {
			if p, err := strconv.Atoi(bindings[0].HostPort); err == nil {
				st.HostPort = int32(p)
			}
		}
	}
	return st, nil
}

func (d *DockerRuntime) WriteFile(ctx context.Context, handle Handle, target string, content []byte) error {
	cleaned := path.Clean(target)
	if !strings.HasPrefix(cleaned, "/") || cleaned == "/" {
		return fmt.Errorf("容器内路径必须是绝对文件路径: %q", target)
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if dir := path.Dir(cleaned); dir != "/" {
		cur := ""
		for _, part := range strings.Split(strings.TrimPrefix(dir, "/"), "/") {
			if part == "" {
				continue
			}
			cur += "/" + part
			if err := tw.WriteHeader(&tar.Header{
				Name: strings.TrimPrefix(cur, "/"), Mode: 0o755, Typeflag: tar.TypeDir,
			}); err != nil {
				return err
			}
		}
	}
	if err := tw.WriteHeader(&tar.Header{
		Name: strings.TrimPrefix(cleaned, "/"), Mode: 0o644,
		Size: int64(len(content)), Typeflag: tar.TypeReg,
	}); err != nil {
		return err
	}
	if _, err := tw.Write(content); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return d.cli.CopyToContainer(ctx, handle.ContainerID, "/", &buf, container.CopyToContainerOptions{})
}

func (d *DockerRuntime) ListEventContainers(ctx context.Context, eventID int64) ([]ContainerRef, error) {
	list, err := d.cli.ContainerList(ctx, container.ListOptions{
		All:     true,
		Filters: filters.NewArgs(filters.Arg("label", fmt.Sprintf("awd.event=%d", eventID))),
	})
	if err != nil {
		return nil, err
	}
	out := make([]ContainerRef, 0, len(list))
	for _, c := range list {
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		out = append(out, ContainerRef{ID: c.ID, Name: name, State: c.State})
	}
	return out, nil
}

func (d *DockerRuntime) Logs(ctx context.Context, handle Handle, tail int) (string, error) {
	if tail <= 0 {
		tail = 20
	}
	rc, err := d.cli.ContainerLogs(ctx, handle.ContainerID, container.LogsOptions{
		ShowStdout: true, ShowStderr: true, Tail: strconv.Itoa(tail),
	})
	if err != nil {
		return "", err
	}
	defer rc.Close()
	var buf bytes.Buffer
	if _, err := stdcopy.StdCopy(&buf, &buf, io.LimitReader(rc, 8<<10)); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func envSlice(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}

var _ Runtime = (*DockerRuntime)(nil)
```

- [ ] **Step 6: 运行 fake 测试**

Run:

```bash
go test ./internal/gamebox -run TestFake -v
```

Expected: PASS。

- [ ] **Step 7: 写 Docker 集成测试**

`internal/gamebox/docker_integration_test.go`：

```go
package gamebox

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestDockerLifecycleIntegration(t *testing.T) {
	if os.Getenv("TEST_DOCKER") == "" {
		t.Skip("TEST_DOCKER not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	rt, err := NewDockerRuntime()
	if err != nil {
		t.Fatalf("docker client: %v", err)
	}
	defer rt.Close()
	if err := rt.Ping(ctx); err != nil {
		t.Skipf("docker engine unavailable: %v", err)
	}
	imageName := os.Getenv("TEST_DOCKER_IMAGE")
	if imageName == "" {
		imageName = "busybox:1.36"
	}
	if _, err := rt.EnsureImage(ctx, imageName); err != nil {
		t.Skipf("test image unavailable: %v", err)
	}

	eventID := time.Now().UnixNano()
	network, err := rt.EnsureNetwork(ctx, eventID)
	if err != nil {
		t.Fatalf("EnsureNetwork: %v", err)
	}
	t.Cleanup(func() {
		_ = rt.RemoveNetwork(context.Background(), eventID)
	})

	spec := Spec{
		EventID: eventID, TeamID: 1, TargetID: 1, GameboxID: 1,
		Image: imageName, InternalPort: 80, HostPort: 0,
		Env: map[string]string{"PREFLIGHT": "1"}, CPULimit: 0.5,
		MemoryMB: 64, PIDsLimit: 64, NetworkName: network,
		Command: []string{"sleep", "600"}, Preflight: true,
	}
	h, err := rt.Create(ctx, spec)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	defer func() { _ = rt.Remove(context.Background(), h) }()
	st, err := rt.Inspect(ctx, h)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if !st.Running || st.HostPort == 0 {
		t.Fatalf("state = %+v, want running with host port", st)
	}
	if _, err := rt.Logs(ctx, h, 10); err != nil {
		t.Fatalf("Logs: %v", err)
	}
	if err := rt.WriteFile(ctx, h, "/tmp/flag", []byte("flag{test}")); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := rt.Stop(ctx, h); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	st, err = rt.Inspect(ctx, h)
	if err != nil || st.Running {
		t.Fatalf("after stop = %+v, %v", st, err)
	}
	if err := rt.Remove(ctx, h); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := rt.Inspect(ctx, h); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after remove = %v, want ErrNotFound", err)
	}
}
```

- [ ] **Step 8: 运行 Docker 集成测试（可选）**

Run:

```bash
TEST_DOCKER=1 TEST_DOCKER_IMAGE=busybox:1.36 go test ./internal/gamebox -run TestDockerLifecycle -v
```

Expected: 有 Docker 时 PASS；镜像拉取失败时 SKIP。

- [ ] **Step 9: 提交**

```bash
git add go.mod go.sum internal/gamebox
git commit -m "feat: add gamebox orchestrator and docker runtime"
```

---

### Task 4: 持久化 jobs worker

**Files:**
- Create: `internal/worker/worker.go`
- Test: `internal/worker/worker_test.go`

**Interfaces:**
- Consumes: `db.EnqueueJob`、`db.ClaimJob`、`db.CompleteJob`、`db.RetryJob`、`db.FailJob`、`db.TouchJob`、`db.RequeueStaleJobs`。
- Produces: `worker.Handler func(ctx context.Context, payload json.RawMessage) error`、`worker.Config`、`worker.New(cfg) *Worker`、`(*Worker).Run(ctx)`、`(*Worker).ProcessOne(ctx) (bool, error)`、`(*Worker).RequeueStale(ctx) error`。

- [ ] **Step 1: 写 worker 测试**

`internal/worker/worker_test.go`：

```go
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func testWorker(t *testing.T, handlers map[string]Handler) (*Worker, *db.Queries) {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	w := New(Config{
		Pool: pool, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		ID: "test-worker", PollInterval: time.Millisecond, Concurrency: 1,
		Handlers: handlers,
	})
	return w, q
}

func enqueue(t *testing.T, q *db.Queries, kind string, maxAttempts int32) db.Job {
	t.Helper()
	job, err := q.EnqueueJob(context.Background(), db.EnqueueJobParams{
		Kind: kind, Payload: []byte(`{"event_id":1}`),
		RunAt:       pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
		MaxAttempts: maxAttempts,
	})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	return job
}

func TestWorkerCompletesJob(t *testing.T) {
	var calls int32
	w, q := testWorker(t, map[string]Handler{
		"ok": func(context.Context, json.RawMessage) error {
			atomic.AddInt32(&calls, 1)
			return nil
		},
	})
	job := enqueue(t, q, "ok", 3)
	processed, err := w.ProcessOne(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessOne = %v, %v", processed, err)
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("handler calls = %d, want 1", calls)
	}
	got, err := q.GetJob(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}
	if got.Status != "done" || got.Attempts != 1 {
		t.Fatalf("job = %s/%d, want done/1", got.Status, got.Attempts)
	}
}

func TestWorkerRetriesThenFails(t *testing.T) {
	w, q := testWorker(t, map[string]Handler{
		"fail": func(context.Context, json.RawMessage) error { return errors.New("boom") },
	})
	job := enqueue(t, q, "fail", 2)

	if _, err := w.ProcessOne(context.Background()); err != nil {
		t.Fatalf("first ProcessOne: %v", err)
	}
	got, _ := q.GetJob(context.Background(), job.ID)
	if got.Status != "pending" || got.Attempts != 1 || got.LastError != "boom" {
		t.Fatalf("after first failure = %s/%d/%q", got.Status, got.Attempts, got.LastError)
	}
	if _, err := w.cfg.Pool.Exec(context.Background(),
		`UPDATE jobs SET run_at=now() - interval '1 second' WHERE id=$1`, job.ID); err != nil {
		t.Fatalf("make runnable: %v", err)
	}
	if _, err := w.ProcessOne(context.Background()); err != nil {
		t.Fatalf("second ProcessOne: %v", err)
	}
	got, _ = q.GetJob(context.Background(), job.ID)
	if got.Status != "failed" || got.Attempts != 2 {
		t.Fatalf("after second failure = %s/%d, want failed/2", got.Status, got.Attempts)
	}
}

func TestWorkerRecoversPanic(t *testing.T) {
	w, q := testWorker(t, map[string]Handler{
		"panic": func(context.Context, json.RawMessage) error { panic("kaboom") },
	})
	job := enqueue(t, q, "panic", 1)
	if _, err := w.ProcessOne(context.Background()); err != nil {
		t.Fatalf("ProcessOne: %v", err)
	}
	got, _ := q.GetJob(context.Background(), job.ID)
	if got.Status != "failed" || got.LastError == "" {
		t.Fatalf("panic job = %s/%q, want failed with error", got.Status, got.LastError)
	}
}

func TestWorkerRequeuesStaleJobs(t *testing.T) {
	w, q := testWorker(t, map[string]Handler{"ok": func(context.Context, json.RawMessage) error { return nil }})
	job := enqueue(t, q, "ok", 3)
	if _, err := w.cfg.Pool.Exec(context.Background(),
		`UPDATE jobs SET status='running', locked_by='dead', locked_at=now() - interval '10 minutes' WHERE id=$1`,
		job.ID); err != nil {
		t.Fatalf("mark stale: %v", err)
	}
	if err := w.RequeueStale(context.Background()); err != nil {
		t.Fatalf("RequeueStale: %v", err)
	}
	got, _ := q.GetJob(context.Background(), job.ID)
	if got.Status != "pending" || got.LockedBy.Valid {
		t.Fatalf("stale job = %+v, want pending with no lock", got)
	}
}

func TestWorkerProcessOneReturnsFalseWhenIdle(t *testing.T) {
	w, _ := testWorker(t, nil)
	processed, err := w.ProcessOne(context.Background())
	if err != nil || processed {
		t.Fatalf("ProcessOne = %v, %v, want false/nil", processed, err)
	}
}

func TestWorkerUnknownKindFails(t *testing.T) {
	w, q := testWorker(t, nil)
	job := enqueue(t, q, "missing", 1)
	if _, err := w.ProcessOne(context.Background()); err != nil {
		t.Fatalf("ProcessOne: %v", err)
	}
	got, _ := q.GetJob(context.Background(), job.ID)
	if got.Status != "failed" || got.LastError == "" {
		t.Fatalf("unknown kind job = %s/%q", got.Status, got.LastError)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/worker -v
```

Expected: FAIL（`New`/`Config` 未定义）。

- [ ] **Step 3: 实现 worker**

`internal/worker/worker.go`：

```go
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/store/db"
)

type Handler func(ctx context.Context, payload json.RawMessage) error

type Config struct {
	Pool         *pgxpool.Pool
	Logger       *slog.Logger
	ID           string
	PollInterval time.Duration
	Lease        time.Duration
	Concurrency  int
	Handlers     map[string]Handler
}

type Worker struct {
	cfg Config
	q   *db.Queries
}

func New(cfg Config) *Worker {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = time.Second
	}
	if cfg.Lease <= 0 {
		cfg.Lease = time.Minute
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 4
	}
	if cfg.ID == "" {
		host, _ := os.Hostname()
		cfg.ID = fmt.Sprintf("%s-%d-%d", host, os.Getpid(), time.Now().UnixNano())
	}
	return &Worker{cfg: cfg, q: db.New(cfg.Pool)}
}

func (w *Worker) Run(ctx context.Context) {
	if err := w.RequeueStale(ctx); err != nil {
		w.cfg.Logger.Warn("requeue stale jobs failed", "error", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < w.cfg.Concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.loop(ctx)
		}()
	}
	<-ctx.Done()
	wg.Wait()
}

func (w *Worker) loop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		processed, err := w.ProcessOne(ctx)
		if err != nil {
			w.cfg.Logger.Warn("job processing failed", "error", err)
		}
		if processed && err == nil {
			continue
		}
		timer := time.NewTimer(w.cfg.PollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// ProcessOne claims at most one job and runs it. It returns false when the
// queue is empty. A returned error is a queue/storage error, not a handler
// error: handler failures are recorded on the job row.
func (w *Worker) ProcessOne(ctx context.Context) (bool, error) {
	job, err := w.q.ClaimJob(ctx, w.cfg.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	heartbeatCtx, stopHeartbeat := context.WithCancel(context.Background())
	defer stopHeartbeat()
	go w.heartbeat(heartbeatCtx, job.ID)

	handler, ok := w.cfg.Handlers[job.Kind]
	var runErr error
	if !ok {
		runErr = fmt.Errorf("未知任务类型 %q", job.Kind)
	} else {
		runErr = safeRun(handler, ctx, job.Payload)
	}
	stopHeartbeat()

	if runErr == nil {
		return true, w.q.CompleteJob(ctx, job.ID)
	}
	if ctx.Err() != nil {
		// Shutdown cancelled the handler: put the job back without burning an
		// attempt's backoff so it runs immediately after restart.
		bg, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = w.q.RetryJob(bg, db.RetryJobParams{ID: job.ID, LastError: "worker stopped", DelaySeconds: 0})
		return true, nil
	}
	if job.Attempts >= job.MaxAttempts {
		return true, w.q.FailJob(ctx, db.FailJobParams{ID: job.ID, LastError: runErr.Error()})
	}
	return true, w.q.RetryJob(ctx, db.RetryJobParams{
		ID: job.ID, LastError: runErr.Error(), DelaySeconds: backoffSeconds(job.Attempts),
	})
}

func (w *Worker) RequeueStale(ctx context.Context) error {
	_, err := w.q.RequeueStaleJobs(ctx, 300)
	return err
}

func (w *Worker) heartbeat(ctx context.Context, jobID int64) {
	ticker := time.NewTicker(w.cfg.Lease / 2)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			touchCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = w.q.TouchJob(touchCtx, jobID)
			cancel()
		}
	}
}

func safeRun(handler Handler, ctx context.Context, payload json.RawMessage) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("panic: %v", recovered)
		}
	}()
	return handler(ctx, payload)
}

func backoffSeconds(attempts int32) int32 {
	if attempts > 6 {
		return 60
	}
	return 1 << attempts
}
```

- [ ] **Step 4: 运行测试确认通过**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/worker -v
```

Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/worker
git commit -m "feat: add persistent job worker"
```

---

### Task 5: Checker 执行器（脚本 + 内置 HTTP）

**Files:**
- Modify: `internal/target/target.go`
- Create: `internal/checker/checker.go`
- Create: `internal/checker/script.go`
- Create: `internal/checker/http.go`
- Create: `internal/checker/limiter.go`
- Test: `internal/checker/checker_test.go`

**Interfaces:**
- Consumes: `target.ResolveCheckerScript`、`target.ParseBuiltinHTTP`、`db.Target`。
- Produces:
  - `checker.Status`：`ok`/`mumble`/`down`/`error`
  - `checker.Input{Host string; Port int; TeamID int64; TeamName, TargetName string; Round int; Flag string; Timeout time.Duration}`
  - `checker.Result{Status Status; Message string; LatencyMS int64; ExitCode int; Stderr string}`
  - `checker.Checker`：`Check(ctx, Input) Result`、`Put(ctx, Input) error`
  - `checker.NewScript(checkerDir, rel string) (*Script, error)`
  - `checker.NewHTTP(target.BuiltinHTTP) *HTTP`
  - `checker.ForTarget(db.Target, checkerDir string) (Checker, error)`
  - `checker.NewLimiter(global, perTarget int) *Limiter`、`(*Limiter).Acquire(ctx, targetID) (release func(), err error)`
  - `target.ResolveCheckerScript(checkerDir, raw string) (string, error)`

- [ ] **Step 1: 写 checker 测试**

`internal/checker/checker_test.go`：

```go
package checker

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/target"
)

func writeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

func scriptChecker(t *testing.T, dir, name, body string) *Script {
	t.Helper()
	writeScript(t, dir, name, body)
	c, err := NewScript(dir, name)
	if err != nil {
		t.Fatalf("NewScript: %v", err)
	}
	return c
}

func TestScriptExitCodes(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name   string
		body   string
		status Status
	}{
		{"ok", "#!/bin/sh\necho fine\nexit 0\n", StatusOK},
		{"mumble", "#!/bin/sh\necho shaky\nexit 1\n", StatusMumble},
		{"down", "#!/bin/sh\necho gone\nexit 2\n", StatusDown},
		{"error", "#!/bin/sh\necho broken\nexit 3\n", StatusError},
		{"unexpected", "#!/bin/sh\nexit 7\n", StatusError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := scriptChecker(t, dir, tc.name+".sh", tc.body)
			res := c.Check(context.Background(), Input{Timeout: time.Second})
			if res.Status != tc.status {
				t.Fatalf("status = %s, want %s (message %q)", res.Status, tc.status, res.Message)
			}
		})
	}
}

func TestScriptEnvAndMessage(t *testing.T) {
	dir := t.TempDir()
	c := scriptChecker(t, dir, "env.sh", "#!/bin/sh\nprintf '%s|%s|%s|%s\\n' \"$AWD_HOST\" \"$AWD_PORT\" \"$AWD_FLAG\" \"$AWD_TEAM_NAME\"\n")
	res := c.Check(context.Background(), Input{
		Host: "10.0.0.1", Port: 20001, Flag: "flag{abc}",
		TeamName: "Blue Team", Timeout: time.Second,
	})
	if res.Status != StatusOK {
		t.Fatalf("status = %s, message %q", res.Status, res.Message)
	}
	if res.Message != "10.0.0.1|20001|flag{abc}|Blue Team" {
		t.Fatalf("message = %q", res.Message)
	}
}

func TestScriptTimeoutKillsProcessGroup(t *testing.T) {
	dir := t.TempDir()
	c := scriptChecker(t, dir, "hang.sh", "#!/bin/sh\nsleep 30 &\necho $! > \"$(dirname \"$0\")/child.pid\"\nwait\n")
	res := c.Check(context.Background(), Input{Timeout: time.Second})
	if res.Status != StatusDown {
		t.Fatalf("timeout status = %s, want down (message %q)", res.Status, res.Message)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "child.pid"))
	if err != nil {
		t.Fatalf("child pid file: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("parse pid: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("child process %d survived timeout (kill err %v)", pid, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestScriptTruncatesOutput(t *testing.T) {
	dir := t.TempDir()
	c := scriptChecker(t, dir, "loud.sh", "#!/bin/sh\nhead -c 5000 /dev/zero | tr '\\0' 'a'\n")
	res := c.Check(context.Background(), Input{Timeout: time.Second})
	if len(res.Message) > 1100 {
		t.Fatalf("message length = %d, want <= 1100", len(res.Message))
	}
}

func TestScriptRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	if _, err := NewScript(dir, "../evil.sh"); err == nil {
		t.Fatalf("traversal path accepted")
	}
}

func TestHTTPChecker(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("service ok"))
	})
	mux.HandleFunc("/bad", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(u.Port())
	host := u.Hostname()

	ok := NewHTTP(target.BuiltinHTTP{
		URL: "http://{host}:{port}/health", Method: "GET",
		ExpectedStatus: []int{200}, BodyContains: "ok", TimeoutMS: 1000,
	})
	res := ok.Check(context.Background(), Input{Host: host, Port: port})
	if res.Status != StatusOK {
		t.Fatalf("health status = %s, message %q", res.Status, res.Message)
	}
	bad := NewHTTP(target.BuiltinHTTP{
		URL: "http://{host}:{port}/bad", Method: "GET",
		ExpectedStatus: []int{200}, TimeoutMS: 1000,
	})
	if res := bad.Check(context.Background(), Input{Host: host, Port: port}); res.Status != StatusDown {
		t.Fatalf("bad status = %s, want down", res.Status)
	}
	body := NewHTTP(target.BuiltinHTTP{
		URL: "http://{host}:{port}/health", Method: "GET",
		ExpectedStatus: []int{200}, BodyContains: "missing", TimeoutMS: 1000,
	})
	if res := body.Check(context.Background(), Input{Host: host, Port: port}); res.Status != StatusDown {
		t.Fatalf("body mismatch status = %s, want down", res.Status)
	}
}

func TestLimiterHonorsGlobalAndTargetLimits(t *testing.T) {
	l := NewLimiter(2, 1)
	ctx := context.Background()
	release1, err := l.Acquire(ctx, 1)
	if err != nil {
		t.Fatalf("acquire target 1: %v", err)
	}
	blocked, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := l.Acquire(blocked, 1); err == nil {
		t.Fatalf("second per-target acquire should block")
	}
	release2, err := l.Acquire(ctx, 2)
	if err != nil {
		t.Fatalf("acquire target 2: %v", err)
	}
	blocked2, cancel2 := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel2()
	if _, err := l.Acquire(blocked2, 3); err == nil {
		t.Fatalf("third global acquire should block")
	}
	release1()
	release2()
	release3, err := l.Acquire(ctx, 3)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	release3()
}

func TestForTargetRejectsUnknownType(t *testing.T) {
	if _, err := ForTarget(dbTarget("magic"), t.TempDir()); err == nil {
		t.Fatalf("unknown checker type accepted")
	}
}

func dbTarget(checkerType string) db.Target {
	return db.Target{CheckerType: checkerType}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
go test ./internal/checker -v
```

Expected: FAIL（`checker` 包不存在）。

- [ ] **Step 3: 导出 Checker 路径解析**

在 `internal/target/target.go` 中把 `validateCheckerScript` 的检查逻辑抽成导出的 `ResolveCheckerScript`，保持所有错误文案不变：

```go
// ResolveCheckerScript resolves a checker path relative to CHECKER_DIR and
// returns the symlink-resolved absolute path. Absolute paths and ".." escapes
// are rejected before any filesystem access.
func ResolveCheckerScript(checkerDir, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("Checker 脚本路径不能为空")
	}
	if utf8.RuneCountInString(raw) > checkerPathMaxLen {
		return "", fmt.Errorf("Checker 脚本路径不能超过 %d 个字符", checkerPathMaxLen)
	}
	if filepath.IsAbs(raw) {
		return "", errors.New("Checker 脚本路径必须是相对 CHECKER_DIR 的路径")
	}
	cleaned := filepath.Clean(raw)
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(os.PathSeparator)) {
		return "", errors.New("Checker 脚本路径不能越出 CHECKER_DIR")
	}
	base, err := filepath.Abs(checkerDir)
	if err != nil {
		return "", errors.New("CHECKER_DIR 配置无效")
	}
	candidate := filepath.Join(base, cleaned)
	if !withinDir(base, candidate) {
		return "", errors.New("Checker 脚本路径不能越出 CHECKER_DIR")
	}
	resolvedBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		resolvedBase = base
	}
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", errors.New("Checker 脚本不存在")
	}
	if !withinDir(resolvedBase, resolved) {
		return "", errors.New("Checker 脚本路径不能越出 CHECKER_DIR")
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", errors.New("Checker 脚本不存在")
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("Checker 脚本必须是普通文件")
	}
	if info.Mode().Perm()&0o111 == 0 {
		return "", errors.New("Checker 脚本不可执行")
	}
	return resolved, nil
}

func validateCheckerScript(checkerDir, raw string) string {
	if _, err := ResolveCheckerScript(checkerDir, raw); err != nil {
		return err.Error()
	}
	return ""
}
```

`target.go` 需要新增 `errors` import。

- [ ] **Step 4: 实现 checker 核心与脚本执行器**

`internal/checker/checker.go`：

```go
package checker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/target"
)

type Status string

const (
	StatusOK     Status = "ok"
	StatusMumble Status = "mumble"
	StatusDown   Status = "down"
	StatusError  Status = "error"
)

type Input struct {
	Host       string
	Port       int
	TeamID     int64
	TeamName   string
	TargetName string
	Round      int
	Flag       string
	Timeout    time.Duration
}

type Result struct {
	Status    Status `json:"status"`
	Message   string `json:"message"`
	LatencyMS int64  `json:"latency_ms"`
	ExitCode  int    `json:"exit_code,omitempty"`
	Stderr    string `json:"-"`
}

type Checker interface {
	Check(ctx context.Context, in Input) Result
	Put(ctx context.Context, in Input) error
}

func ForTarget(t db.Target, checkerDir string) (Checker, error) {
	switch t.CheckerType {
	case "script":
		if !t.CheckerPath.Valid {
			return nil, errors.New("缺少 Checker 脚本路径")
		}
		return NewScript(checkerDir, t.CheckerPath.String)
	case "builtin_http":
		cfg, err := target.ParseBuiltinHTTP(t.CheckerConfig)
		if err != nil {
			return nil, err
		}
		return NewHTTP(cfg), nil
	default:
		return nil, fmt.Errorf("未知 Checker 类型 %q", t.CheckerType)
	}
}
```

`internal/checker/script.go`：

```go
package checker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/decimo/shrike/internal/target"
)

type Script struct {
	path string
}

func NewScript(checkerDir, rel string) (*Script, error) {
	resolved, err := target.ResolveCheckerScript(checkerDir, rel)
	if err != nil {
		return nil, err
	}
	return &Script{path: resolved}, nil
}

func (s *Script) Check(ctx context.Context, in Input) Result {
	return s.run(ctx, "check", in)
}

func (s *Script) Put(ctx context.Context, in Input) error {
	res := s.run(ctx, "put", in)
	if res.Status != StatusOK {
		return fmt.Errorf("%s: %s", res.Status, res.Message)
	}
	return nil
}

func (s *Script) run(parent context.Context, sub string, in Input) Result {
	timeout := in.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	work, err := os.MkdirTemp("", "shrike-checker-")
	if err != nil {
		return Result{Status: StatusError, Message: "创建临时目录失败"}
	}
	defer os.RemoveAll(work)

	cmd := exec.CommandContext(ctx, s.path, sub)
	cmd.Dir = work
	cmd.Env = checkerEnv(in, work, timeout)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 2 * time.Second

	stdout := &limitedBuffer{limit: 1024}
	stderr := &limitedBuffer{limit: 8 * 1024}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	start := time.Now()
	err = cmd.Run()
	res := Result{
		LatencyMS: time.Since(start).Milliseconds(),
		Stderr:    stderr.String(),
	}

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		res.Status = StatusDown
		res.Message = "检查超时"
		return res
	}
	if parent.Err() != nil {
		res.Status = StatusError
		res.Message = "检查被取消"
		return res
	}

	var exitErr *exec.ExitError
	switch {
	case err == nil:
		res.Status = StatusOK
		res.Message = "ok"
	case errors.As(err, &exitErr):
		res.ExitCode = exitErr.ExitCode()
		switch exitErr.ExitCode() {
		case 1:
			res.Status = StatusMumble
			res.Message = "mumble"
		case 2:
			res.Status = StatusDown
			res.Message = "down"
		case 3:
			res.Status = StatusError
			res.Message = "checker error"
		default:
			res.Status = StatusError
			res.Message = fmt.Sprintf("checker 异常退出（exit %d）", exitErr.ExitCode())
		}
	default:
		res.Status = StatusError
		res.Message = "启动 Checker 失败"
	}

	if msg := firstLine(stdout.String()); msg != "" {
		res.Message = msg
	}
	return res
}

func checkerEnv(in Input, work string, timeout time.Duration) []string {
	env := []string{
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"HOME=" + work,
		"TMPDIR=" + work,
		"AWD_HOST=" + in.Host,
		"AWD_PORT=" + strconv.Itoa(in.Port),
		"AWD_TEAM_ID=" + strconv.FormatInt(in.TeamID, 10),
		"AWD_TEAM_NAME=" + in.TeamName,
		"AWD_TARGET=" + in.TargetName,
		"AWD_ROUND=" + strconv.Itoa(in.Round),
		"AWD_FLAG=" + in.Flag,
		"AWD_TIMEOUT_MS=" + strconv.FormatInt(timeout.Milliseconds(), 10),
	}
	return env
}

func firstLine(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if i := strings.IndexByte(raw, '\n'); i >= 0 {
		raw = raw[:i]
	}
	raw = strings.TrimSpace(raw)
	if len(raw) > 1024 {
		raw = raw[:1024]
	}
	raw = strings.ToValidUTF8(raw, "�")
	if !utf8.ValidString(raw) {
		return ""
	}
	return raw
}

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len() >= b.limit {
		b.truncated = true
		return len(p), nil
	}
	remain := b.limit - b.buf.Len()
	if len(p) > remain {
		_, _ = b.buf.Write(p[:remain])
		b.truncated = true
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) String() string {
	if b.truncated {
		return b.buf.String() + "…"
	}
	return b.buf.String()
}
```

- [ ] **Step 5: 实现内置 HTTP 与限流器**

`internal/checker/http.go`：

```go
package checker

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/decimo/shrike/internal/target"
)

type HTTP struct {
	cfg target.BuiltinHTTP
}

func NewHTTP(cfg target.BuiltinHTTP) *HTTP {
	return &HTTP{cfg: cfg}
}

func (h *HTTP) Check(ctx context.Context, in Input) Result {
	start := time.Now()
	u := strings.ReplaceAll(h.cfg.URL, "{host}", in.Host)
	u = strings.ReplaceAll(u, "{port}", strconv.Itoa(in.Port))

	timeout := time.Duration(h.cfg.TimeoutMS) * time.Millisecond
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, h.cfg.Method, u, nil)
	if err != nil {
		return Result{Status: StatusError, Message: "构造 HTTP 请求失败", LatencyMS: time.Since(start).Milliseconds()}
	}

	transport := &http.Transport{}
	if h.cfg.TLSSkipVerify {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // 由靶机配置显式开启
	}
	client := &http.Client{Transport: transport}
	resp, err := client.Do(req)
	if err != nil {
		status := StatusDown
		if errors.Is(err, context.DeadlineExceeded) {
			status = StatusDown
		}
		return Result{Status: status, Message: "请求失败: " + err.Error(), LatencyMS: time.Since(start).Milliseconds()}
	}
	defer resp.Body.Close()

	expected := false
	for _, code := range h.cfg.ExpectedStatus {
		if resp.StatusCode == code {
			expected = true
			break
		}
	}
	if !expected {
		return Result{
			Status: StatusDown,
			Message: fmt.Sprintf("状态码 %d 不在期望列表 %v 中", resp.StatusCode, h.cfg.ExpectedStatus),
			LatencyMS: time.Since(start).Milliseconds(),
		}
	}
	if h.cfg.BodyContains != "" {
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return Result{Status: StatusError, Message: "读取响应失败", LatencyMS: time.Since(start).Milliseconds()}
		}
		if !strings.Contains(string(body), h.cfg.BodyContains) {
			return Result{Status: StatusDown, Message: "响应正文缺少期望内容", LatencyMS: time.Since(start).Milliseconds()}
		}
	}
	return Result{Status: StatusOK, Message: "ok", LatencyMS: time.Since(start).Milliseconds()}
}

func (h *HTTP) Put(context.Context, Input) error {
	return errors.New("内置 HTTP Checker 不支持 Flag 注入")
}
```

`internal/checker/limiter.go`：

```go
package checker

import (
	"context"
	"sync"
)

type Limiter struct {
	global    chan struct{}
	perTarget sync.Map
	limit     int
}

func NewLimiter(global, perTarget int) *Limiter {
	if global <= 0 {
		global = 64
	}
	if perTarget <= 0 {
		perTarget = 4
	}
	return &Limiter{global: make(chan struct{}, global), limit: perTarget}
}

func (l *Limiter) Acquire(ctx context.Context, targetID int64) (func(), error) {
	sem := l.targetSem(targetID)
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case l.global <- struct{}{}:
	case <-ctx.Done():
		<-sem
		return nil, ctx.Err()
	}
	return func() {
		<-l.global
		<-sem
	}, nil
}

func (l *Limiter) targetSem(targetID int64) chan struct{} {
	if v, ok := l.perTarget.Load(targetID); ok {
		return v.(chan struct{})
	}
	sem := make(chan struct{}, l.limit)
	actual, _ := l.perTarget.LoadOrStore(targetID, sem)
	return actual.(chan struct{})
}
```

- [ ] **Step 6: 运行测试确认通过**

Run:

```bash
go test ./internal/target ./internal/checker -v
```

Expected: PASS（`target` 既有测试仍通过，checker 新测试通过）。

- [ ] **Step 7: 提交**

```bash
git add internal/target internal/checker
git commit -m "feat: add script and HTTP checker runners"
```

---

### Task 6: GameBox provision 服务

**Files:**
- Create: `internal/gamebox/service.go`
- Test: `internal/gamebox/service_provision_test.go`

**Interfaces:**
- Consumes: `db.Queries`、`db.ListApprovedTeamsByEvent`、`db.ListEnabledTargetsByEvent`、`Runtime`、`PortPool`、`event.CanEdit`/状态常量、`target.FromDB`。
- Produces:
  - `gamebox.ServiceConfig`、`gamebox.NewService(cfg) *Service`
  - `(*Service).List(ctx, eventID) ([]GameboxView, error)`
  - `(*Service).Provision(ctx, eventID) (ProvisionReport, error)`
  - `gamebox.CanProvision(status event.Status) bool`、`gamebox.CanReset(status event.Status) bool`
  - `gamebox.ProvisionReport`、`gamebox.GameboxError`、`gamebox.GameboxView`
  - 常量 `JobKindProvision = "gamebox.provision"`、`JobKindStop = "gamebox.stop"`、`JobKindTeardown = "gamebox.teardown"`
  - `gamebox.ProvisionPayload`、`gamebox.TeardownPayload`、`gamebox.EnqueueProvision`、`gamebox.EnqueueTeardown`（本任务先写 provision 相关，teardown 入队函数在 Task 7 补齐；本任务仅定义常量与 payload 类型，避免 Task 7 改接口）。`EnqueueProvision` 本任务实现。
  - `gamebox.ErrEventState`、`gamebox.ErrBusy`、`gamebox.ErrGameboxesExist`

- [ ] **Step 1: 写 provision 测试**

`internal/gamebox/service_provision_test.go`：

```go
package gamebox

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/store/storetest"
)

func seedServiceEvent(t *testing.T, pool *pgxpool.Pool, status string) (eventID, targetID int64) {
	t.Helper()
	ctx := context.Background()
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name, screen_token, status) VALUES ('m2', 'tok', $1) RETURNING id`,
		status).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id, name, image, internal_port, enabled)
		 VALUES ($1, 'web', 'nginx:latest', 80, true) RETURNING id`,
		eventID).Scan(&targetID); err != nil {
		t.Fatalf("insert target: %v", err)
	}
	return eventID, targetID
}

func seedTeam(t *testing.T, pool *pgxpool.Pool, eventID int64, name, status string) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO teams (event_id, name, invite_code, status) VALUES ($1,$2,$3,$4) RETURNING id`,
		eventID, name, "inv-"+name, status).Scan(&id); err != nil {
		t.Fatalf("insert team %s: %v", name, err)
	}
	return id
}

func newTestService(pool *pgxpool.Pool, rt Runtime, ports PortPool) *Service {
	return NewService(ServiceConfig{
		Pool: pool, Runtime: rt, Ports: ports, Concurrency: 2,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

func TestProvisionCreatesOnlyApprovedTeamsAndEnabledTargets(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, targetID := seedServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")
	seedTeam(t, pool, eventID, "Red", "approved")
	seedTeam(t, pool, eventID, "Pending", "pending")
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO targets (event_id, name, image, internal_port, enabled)
		 VALUES ($1, 'disabled', 'nginx:latest', 81, false)`, eventID); err != nil {
		t.Fatalf("insert disabled target: %v", err)
	}

	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 46000, End: 46010})
	report, err := svc.Provision(context.Background(), eventID)
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if report.Created != 2 || report.Failed != 0 {
		t.Fatalf("report = %+v, want 2 created", report)
	}
	boxes, err := svc.List(context.Background(), eventID)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(boxes) != 2 {
		t.Fatalf("gameboxes = %d, want 2", len(boxes))
	}
	ports := map[int32]bool{}
	for _, gb := range boxes {
		if gb.Status != "running" || gb.ContainerID == "" || gb.HostPort == nil {
			t.Fatalf("gamebox = %+v, want running with container and port", gb)
		}
		if ports[*gb.HostPort] {
			t.Fatalf("duplicate host port %d", *gb.HostPort)
		}
		ports[*gb.HostPort] = true
		if gb.TargetID != targetID {
			t.Fatalf("target_id = %d, want %d", gb.TargetID, targetID)
		}
	}
	if fake.CreateCalls() != 2 {
		t.Fatalf("Create calls = %d, want 2", fake.CreateCalls())
	}
}

func TestProvisionIsIdempotent(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 46100, End: 46110})

	if _, err := svc.Provision(context.Background(), eventID); err != nil {
		t.Fatalf("first Provision: %v", err)
	}
	report, err := svc.Provision(context.Background(), eventID)
	if err != nil {
		t.Fatalf("second Provision: %v", err)
	}
	if report.Created != 0 || report.Skipped != 1 {
		t.Fatalf("second report = %+v, want 0 created / 1 skipped", report)
	}
	if fake.CreateCalls() != 1 {
		t.Fatalf("Create calls = %d, want 1", fake.CreateCalls())
	}
}

func TestProvisionRejectsDraftEvent(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "draft")
	seedTeam(t, pool, eventID, "Blue", "approved")
	svc := newTestService(pool, NewFake(), PortPool{Start: 46200, End: 46210})
	if _, err := svc.Provision(context.Background(), eventID); !errors.Is(err, ErrEventState) {
		t.Fatalf("Provision draft error = %v, want ErrEventState", err)
	}
	var count int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM gameboxes WHERE event_id=$1`, eventID).Scan(&count); err != nil {
		t.Fatalf("count gameboxes: %v", err)
	}
	if count != 0 {
		t.Fatalf("draft provision created %d gameboxes", count)
	}
}

func TestProvisionPartialFailureMarksErrorAndRetries(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	fake.CreateErr = errors.New("docker down")
	svc := newTestService(pool, fake, PortPool{Start: 46300, End: 46310})

	report, err := svc.Provision(context.Background(), eventID)
	if err == nil {
		t.Fatalf("Provision with failing runtime should return error")
	}
	if report.Failed != 1 {
		t.Fatalf("report = %+v, want 1 failed", report)
	}
	boxes, _ := svc.List(context.Background(), eventID)
	if len(boxes) != 1 || boxes[0].Status != "error" || !strings.Contains(boxes[0].LastError, "docker down") {
		t.Fatalf("gamebox after failure = %+v", boxes)
	}

	fake.CreateErr = nil
	report, err = svc.Provision(context.Background(), eventID)
	if err != nil {
		t.Fatalf("retry Provision: %v", err)
	}
	if report.Created != 1 {
		t.Fatalf("retry report = %+v, want 1 created", report)
	}
	boxes, _ = svc.List(context.Background(), eventID)
	if boxes[0].Status != "running" {
		t.Fatalf("retried gamebox status = %q, want running", boxes[0].Status)
	}
}

func TestProvisionPortExhaustionMarksError(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")
	seedTeam(t, pool, eventID, "Red", "approved")
	svc := newTestService(pool, NewFake(), PortPool{Start: 46400, End: 46400})

	report, err := svc.Provision(context.Background(), eventID)
	if err == nil {
		t.Fatalf("Provision with one port and two boxes should fail")
	}
	if report.Created != 1 || report.Failed != 1 {
		t.Fatalf("report = %+v, want 1 created / 1 failed", report)
	}
	var failed int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM gameboxes WHERE event_id=$1 AND status='error'`, eventID).Scan(&failed); err != nil {
		t.Fatalf("count error boxes: %v", err)
	}
	if failed != 1 {
		t.Fatalf("error gameboxes = %d, want 1", failed)
	}
}

func TestProvisionWritesAuditLogs(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")
	svc := newTestService(pool, NewFake(), PortPool{Start: 46500, End: 46510})
	if _, err := svc.Provision(context.Background(), eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	var actions []string
	rows, err := pool.Query(context.Background(),
		`SELECT action FROM audit_logs WHERE event_id=$1 ORDER BY id`, eventID)
	if err != nil {
		t.Fatalf("query audit: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var action string
		if err := rows.Scan(&action); err != nil {
			t.Fatalf("scan action: %v", err)
		}
		actions = append(actions, action)
	}
	if len(actions) != 1 || actions[0] != "gamebox.created" {
		t.Fatalf("audit actions = %v, want [gamebox.created]", actions)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/gamebox -run TestProvision -v
```

Expected: FAIL（`Service`/`NewService` 未定义）。

- [ ] **Step 3: 实现 provision 服务**

`internal/gamebox/service.go`：

```go
package gamebox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/target"
)

var (
	ErrEventState     = errors.New("gamebox: 当前赛事状态不允许该操作")
	ErrBusy           = errors.New("gamebox: 实例正在创建或重置")
	ErrGameboxesExist = errors.New("gamebox: 仍有未回收的实例")
)

const (
	JobKindProvision = "gamebox.provision"
	JobKindStop      = "gamebox.stop"
	JobKindTeardown  = "gamebox.teardown"
)

type ProvisionPayload struct {
	EventID int64 `json:"event_id"`
}

type TeardownPayload struct {
	EventID int64 `json:"event_id"`
	Remove  bool  `json:"remove"`
}

type ServiceConfig struct {
	Pool        *pgxpool.Pool
	Logger      *slog.Logger
	Runtime     Runtime
	Ports       PortPool
	Concurrency int
}

type Service struct {
	pool        *pgxpool.Pool
	q           *db.Queries
	rt          Runtime
	ports       PortPool
	log         *slog.Logger
	concurrency int
	locks       sync.Map
}

func NewService(cfg ServiceConfig) *Service {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 4
	}
	return &Service{
		pool: cfg.Pool, q: db.New(cfg.Pool), rt: cfg.Runtime,
		ports: cfg.Ports, log: cfg.Logger, concurrency: cfg.Concurrency,
	}
}

type GameboxView struct {
	ID           int64     `json:"id"`
	EventID      int64     `json:"event_id"`
	TeamID       int64     `json:"team_id"`
	TeamName     string    `json:"team_name"`
	TargetID     int64     `json:"target_id"`
	TargetName   string    `json:"target_name"`
	InternalPort int32     `json:"internal_port"`
	ContainerID  string    `json:"container_id,omitempty"`
	HostPort     *int32    `json:"host_port,omitempty"`
	Status       string    `json:"status"`
	LastError    string    `json:"last_error,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type GameboxError struct {
	GameboxID int64  `json:"gamebox_id"`
	Team      string `json:"team"`
	Target    string `json:"target"`
	Error     string `json:"error"`
}

type ProvisionReport struct {
	Teams    int            `json:"teams"`
	Targets  int            `json:"targets"`
	Created  int            `json:"created"`
	Skipped  int            `json:"skipped"`
	Failed   int            `json:"failed"`
	Errors   []GameboxError `json:"errors,omitempty"`
}

func CanProvision(status event.Status) bool {
	switch status {
	case event.StatusReady, event.StatusRunning, event.StatusPaused:
		return true
	}
	return false
}

func CanReset(status event.Status) bool {
	switch status {
	case event.StatusReady, event.StatusRunning, event.StatusPaused:
		return true
	}
	return false
}

func (s *Service) List(ctx context.Context, eventID int64) ([]GameboxView, error) {
	rows, err := s.q.ListGameboxesWithNames(ctx, eventID)
	if err != nil {
		return nil, err
	}
	out := make([]GameboxView, 0, len(rows))
	for _, row := range rows {
		view := GameboxView{
			ID:           row.ID,
			EventID:      row.EventID,
			TeamID:       row.TeamID,
			TeamName:     row.TeamName,
			TargetID:     row.TargetID,
			TargetName:   row.TargetName,
			InternalPort: row.InternalPort,
			ContainerID:  textFrom(row.ContainerID),
			Status:       row.Status,
			LastError:    row.LastError,
		}
		if row.HostPort.Valid {
			port := row.HostPort.Int32
			view.HostPort = &port
		}
		if row.CreatedAt.Valid {
			view.CreatedAt = row.CreatedAt.Time.UTC()
		}
		if row.UpdatedAt.Valid {
			view.UpdatedAt = row.UpdatedAt.Time.UTC()
		}
		out = append(out, view)
	}
	return out, nil
}

func (s *Service) Provision(ctx context.Context, eventID int64) (ProvisionReport, error) {
	unlock := s.lockEvent(eventID)
	defer unlock()

	var report ProvisionReport
	ev, err := s.q.GetEvent(ctx, eventID)
	if err != nil {
		return report, err
	}
	if !CanProvision(event.Status(ev.Status)) {
		return report, fmt.Errorf("%w: %s", ErrEventState, ev.Status)
	}
	teams, err := s.q.ListApprovedTeamsByEvent(ctx, eventID)
	if err != nil {
		return report, err
	}
	targets, err := s.q.ListEnabledTargetsByEvent(ctx, eventID)
	if err != nil {
		return report, err
	}
	report.Teams, report.Targets = len(teams), len(targets)

	type pair struct {
		team   db.Team
		target db.Target
	}
	pairs := make([]pair, 0, len(teams)*len(targets))
	for _, team := range teams {
		for _, tg := range targets {
			pairs = append(pairs, pair{team: team, target: tg})
		}
	}

	sem := make(chan struct{}, s.concurrency)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, p := range pairs {
		gb, err := s.q.CreateGamebox(ctx, db.CreateGameboxParams{
			EventID: eventID, TeamID: p.team.ID, TargetID: p.target.ID,
		})
		if err != nil {
			mu.Lock()
			report.Failed++
			report.Errors = append(report.Errors, GameboxError{
				Team: p.team.Name, Target: p.target.Name, Error: err.Error(),
			})
			mu.Unlock()
			continue
		}
		switch gb.Status {
		case "running", "creating", "stopped", "removed":
			mu.Lock()
			report.Skipped++
			mu.Unlock()
			continue
		}

		wg.Add(1)
		sem <- struct{}{}
		go func(gbID int64, teamName, targetName string) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := s.provisionOne(ctx, gbID); err != nil {
				mu.Lock()
				report.Failed++
				report.Errors = append(report.Errors, GameboxError{
					GameboxID: gbID, Team: teamName, Target: targetName, Error: err.Error(),
				})
				mu.Unlock()
				return
			}
			mu.Lock()
			report.Created++
			mu.Unlock()
		}(gb.ID, p.team.Name, p.target.Name)
	}
	wg.Wait()

	if report.Failed > 0 {
		return report, fmt.Errorf("gamebox: %d 个实例创建失败", report.Failed)
	}
	return report, nil
}

func (s *Service) provisionOne(ctx context.Context, gameboxID int64) error {
	gb, err := s.q.GetGamebox(ctx, gameboxID)
	if err != nil {
		return err
	}
	ev, err := s.q.GetEvent(ctx, gb.EventID)
	if err != nil {
		return err
	}
	if !CanProvision(event.Status(ev.Status)) {
		return fmt.Errorf("%w: %s", ErrEventState, ev.Status)
	}
	tg, err := s.q.GetTarget(ctx, gb.TargetID)
	if err != nil {
		return err
	}

	if gb.ContainerID.Valid {
		handle := Handle{
			ContainerID: gb.ContainerID.String, InternalPort: tg.InternalPort,
			HostPort: int32From(gb.HostPort),
		}
		st, inspectErr := s.rt.Inspect(ctx, handle)
		switch {
		case inspectErr == nil && st.Running:
			return s.q.SetGameboxRunning(ctx, db.SetGameboxRunningParams{
				ID: gb.ID, ContainerID: st.ContainerID, HostPort: st.HostPort,
			})
		case inspectErr != nil && !errors.Is(inspectErr, ErrNotFound):
			return inspectErr
		}
	}

	claimed, err := s.q.BeginGameboxProvision(ctx, gameboxID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if claimed.ContainerID.Valid {
		handle := Handle{ContainerID: claimed.ContainerID.String, InternalPort: tg.InternalPort}
		if err := s.rt.Remove(ctx, handle); err != nil && !errors.Is(err, ErrNotFound) {
			s.failGamebox(ctx, gameboxID, err)
			return err
		}
	}

	network, err := s.rt.EnsureNetwork(ctx, gb.EventID)
	if err != nil {
		s.failGamebox(ctx, gameboxID, err)
		return err
	}
	if _, err := s.rt.EnsureImage(ctx, tg.Image); err != nil {
		s.failGamebox(ctx, gameboxID, err)
		return err
	}
	port, _, err := s.ensurePort(ctx, claimed)
	if err != nil {
		s.failGamebox(ctx, gameboxID, err)
		return err
	}
	spec, err := buildSpec(claimed, tg, network, port)
	if err != nil {
		s.failGamebox(ctx, gameboxID, err)
		return err
	}

	handle, err := s.rt.Create(ctx, spec)
	if err != nil && isPortConflict(err) {
		newPort, allocErr := s.reallocatePort(ctx, claimed)
		if allocErr == nil {
			spec.HostPort = newPort
			handle, err = s.rt.Create(ctx, spec)
		}
	}
	if err != nil {
		s.failGamebox(ctx, gameboxID, err)
		return err
	}
	if err := s.q.SetGameboxRunning(ctx, db.SetGameboxRunningParams{
		ID: claimed.ID, ContainerID: handle.ContainerID, HostPort: handle.HostPort,
	}); err != nil {
		s.failGamebox(ctx, gameboxID, err)
		return err
	}
	s.audit(ctx, gb.EventID, gameboxID, "gamebox.created", map[string]any{
		"container_id": handle.ContainerID,
		"host_port":    handle.HostPort,
	})
	return nil
}

func buildSpec(gb db.Gamebox, tg db.Target, network string, port int32) (Spec, error) {
	in := target.FromDB(tg)
	env := in.Env
	if env == nil {
		env = map[string]string{}
	}
	cpu := in.CPULimit
	if cpu <= 0 {
		cpu = 1
	}
	mem := int64(tg.MemoryMb)
	if mem <= 0 {
		mem = 512
	}
	pids := int64(tg.PidsLimit)
	if pids <= 0 {
		pids = 256
	}
	return Spec{
		GameboxID: gb.ID, EventID: gb.EventID, TeamID: gb.TeamID, TargetID: gb.TargetID,
		Image: tg.Image, InternalPort: tg.InternalPort, HostPort: port, Env: env,
		CPULimit: cpu, MemoryMB: mem, PIDsLimit: pids, NetworkName: network,
	}, nil
}

func (s *Service) ensurePort(ctx context.Context, gb db.Gamebox) (int32, bool, error) {
	if gb.HostPort.Valid {
		port := gb.HostPort.Int32
		allocs, err := s.q.GetPortAllocationForGamebox(ctx, gb.ID)
		if err != nil {
			return 0, false, err
		}
		owned := false
		for _, alloc := range allocs {
			if alloc.Port == port {
				owned = true
				break
			}
		}
		if owned && PortFree(port) {
			return port, false, nil
		}
		if err := s.inTx(ctx, func(tx pgx.Tx) error {
			return s.ports.Release(ctx, tx, gb.ID)
		}); err != nil {
			return 0, false, err
		}
	}

	var port int32
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		allocated, err := s.ports.Allocate(ctx, tx, gb.EventID, gb.ID)
		if err != nil {
			return err
		}
		port = allocated
		_, err = tx.Exec(ctx, `UPDATE gameboxes SET host_port=$2, updated_at=now() WHERE id=$1`, gb.ID, allocated)
		return err
	})
	return port, gb.HostPort.Valid, err
}

func (s *Service) reallocatePort(ctx context.Context, gb db.Gamebox) (int32, error) {
	var port int32
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := s.ports.Release(ctx, tx, gb.ID); err != nil {
			return err
		}
		allocated, err := s.ports.Allocate(ctx, tx, gb.EventID, gb.ID)
		if err != nil {
			return err
		}
		port = allocated
		_, err = tx.Exec(ctx, `UPDATE gameboxes SET host_port=$2, updated_at=now() WHERE id=$1`, gb.ID, allocated)
		return err
	})
	return port, err
}

func (s *Service) failGamebox(ctx context.Context, gameboxID int64, cause error) {
	msg := truncate(cause.Error(), 1024)
	if err := s.q.SetGameboxError(ctx, db.SetGameboxErrorParams{ID: gameboxID, LastError: msg}); err != nil {
		s.log.Error("mark gamebox error failed", "gamebox_id", gameboxID, "error", err)
	}
	s.log.Warn("gamebox operation failed", "gamebox_id", gameboxID, "error", cause)
}

func (s *Service) audit(ctx context.Context, eventID, gameboxID int64, action string, detail any) {
	raw, err := json.Marshal(detail)
	if err != nil {
		raw = []byte(`{"error":"detail_marshal_failed"}`)
	}
	err = s.q.InsertEventAuditLog(ctx, db.InsertEventAuditLogParams{
		EventID:    pgtype.Int8{Int64: eventID, Valid: true},
		Action:     action,
		TargetType: pgtype.Text{String: "gamebox", Valid: true},
		TargetID:   pgtype.Text{String: strconv.FormatInt(gameboxID, 10), Valid: true},
		Detail:     raw,
	})
	if err != nil {
		s.log.Error("gamebox audit insert failed", "event_id", eventID, "gamebox_id", gameboxID, "error", err)
	}
}

func (s *Service) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) lockEvent(eventID int64) func() {
	v, _ := s.locks.LoadOrStore(eventID, &sync.Mutex{})
	m := v.(*sync.Mutex)
	m.Lock()
	return m.Unlock
}

func int32From(v pgtype.Int4) int32 {
	if v.Valid {
		return v.Int32
	}
	return 0
}

func textFrom(v pgtype.Text) string {
	if v.Valid {
		return v.String
	}
	return ""
}

func truncate(raw string, max int) string {
	if len(raw) <= max {
		return raw
	}
	return raw[:max]
}

func isPortConflict(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "address already in use") ||
		strings.Contains(msg, "port is already allocated") ||
		strings.Contains(msg, "ports are not available")
}

func EnqueueProvision(ctx context.Context, q *db.Queries, eventID int64) (db.Job, error) {
	payload, err := json.Marshal(ProvisionPayload{EventID: eventID})
	if err != nil {
		return db.Job{}, err
	}
	return q.EnqueueJob(ctx, db.EnqueueJobParams{
		Kind: JobKindProvision, Payload: payload,
		RunAt:       pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
		MaxAttempts: 3,
	})
}
```

- [ ] **Step 4: 运行测试确认通过**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/gamebox -run TestProvision -v
```

Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/gamebox
git commit -m "feat: provision gameboxes for approved teams and targets"
```

---

### Task 7: 重置、回收与启动对账

**Files:**
- Modify: `internal/gamebox/service.go`
- Modify: `internal/store/queries/gameboxes.sql`
- Generate: `internal/store/db/gameboxes.sql.go`
- Test: `internal/gamebox/service_reset_test.go`
- Test: `internal/gamebox/service_reconcile_test.go`

**Interfaces:**
- Consumes: Task 6 的 `Service`、`Runtime`、`PortPool`，Task 1 的 `ListGameboxesWithContainersByEvent`、`MarkGameboxStopped`。
- Produces:
  - `(*Service).Reset(ctx, gameboxID) (ResetResult, error)`
  - `(*Service).Teardown(ctx, eventID, remove) (TeardownReport, error)`
  - `(*Service).ReconcileEvent(ctx, eventID) (ReconcileReport, error)`
  - `(*Service).ReconcileAll(ctx) (ReconcileReport, error)`
  - `(*Service).HandleProvisionJob(ctx, payload)`、`(*Service).HandleTeardownJob(ctx, payload)`
  - `gamebox.EnqueueTeardown(ctx, q, eventID, remove, runAt) (db.Job, error)`
  - `gamebox.ResetResult`、`gamebox.TeardownReport`、`gamebox.ReconcileReport`、`gamebox.PortMismatch`

- [ ] **Step 1: 增加“只改状态”的停止查询**

在 `internal/store/queries/gameboxes.sql` 追加：

```sql
-- name: MarkGameboxStopped :exec
UPDATE gameboxes SET status='stopped', updated_at=now() WHERE id=$1;
```

Run:

```bash
make generate
```

- [ ] **Step 2: 写重置与回收测试**

`internal/gamebox/service_reset_test.go`：

```go
package gamebox

import (
	"context"
	"errors"
	"net"
	"strconv"
	"testing"

	"github.com/decimo/shrike/internal/store/storetest"
)

func provisionOneBox(t *testing.T, svc *Service, eventID int64) GameboxView {
	t.Helper()
	if _, err := svc.Provision(context.Background(), eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	boxes, err := svc.List(context.Background(), eventID)
	if err != nil || len(boxes) != 1 {
		t.Fatalf("List = %+v, %v", boxes, err)
	}
	return boxes[0]
}

func TestResetReusesPortAndReplacesContainer(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 46600, End: 46610})
	before := provisionOneBox(t, svc, eventID)

	res, err := svc.Reset(context.Background(), before.ID)
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if res.PortChanged {
		t.Fatalf("port changed unexpectedly: %+v", res)
	}
	if res.ContainerID == before.ContainerID {
		t.Fatalf("container id unchanged: %s", res.ContainerID)
	}
	if res.HostPort != *before.HostPort {
		t.Fatalf("host port = %d, want %d", res.HostPort, *before.HostPort)
	}
	after, _ := svc.List(context.Background(), eventID)
	if after[0].Status != "running" || after[0].ContainerID != res.ContainerID {
		t.Fatalf("after reset = %+v", after[0])
	}
}

func TestResetReallocatesWhenPortIsBusy(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 46700, End: 46710})
	before := provisionOneBox(t, svc, eventID)

	ln, err := net.Listen("tcp", "0.0.0.0:"+strconv.Itoa(int(*before.HostPort)))
	if err != nil {
		t.Skipf("cannot occupy gamebox port: %v", err)
	}
	defer ln.Close()

	res, err := svc.Reset(context.Background(), before.ID)
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if !res.PortChanged || res.HostPort == *before.HostPort {
		t.Fatalf("reset result = %+v, want a different port", res)
	}
}

func TestResetConcurrentOnlyOneWins(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 46800, End: 46810})
	before := provisionOneBox(t, svc, eventID)

	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, err := svc.Reset(context.Background(), before.ID)
			errs <- err
		}()
	}
	var busy, ok int
	for i := 0; i < 2; i++ {
		err := <-errs
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrBusy):
			busy++
		default:
			t.Fatalf("unexpected reset error: %v", err)
		}
	}
	if ok != 1 || busy != 1 {
		t.Fatalf("reset outcomes = %d ok / %d busy, want 1/1", ok, busy)
	}
}

func TestResetRejectsCreatingGamebox(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	svc := newTestService(pool, NewFake(), PortPool{Start: 46900, End: 46910})
	box := provisionOneBox(t, svc, eventID)
	if _, err := pool.Exec(context.Background(),
		`UPDATE gameboxes SET status='creating' WHERE id=$1`, box.ID); err != nil {
		t.Fatalf("mark creating: %v", err)
	}
	if _, err := svc.Reset(context.Background(), box.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("reset creating box error = %v, want ErrBusy", err)
	}
}

func TestTeardownStopThenRemove(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 47000, End: 47010})
	box := provisionOneBox(t, svc, eventID)

	report, err := svc.Teardown(context.Background(), eventID, false)
	if err != nil {
		t.Fatalf("stop teardown: %v", err)
	}
	if report.Stopped != 1 {
		t.Fatalf("stop report = %+v", report)
	}
	boxes, _ := svc.List(context.Background(), eventID)
	if boxes[0].Status != "stopped" || boxes[0].HostPort == nil {
		t.Fatalf("after stop = %+v", boxes[0])
	}

	report, err = svc.Teardown(context.Background(), eventID, true)
	if err != nil {
		t.Fatalf("remove teardown: %v", err)
	}
	if report.Removed != 1 {
		t.Fatalf("remove report = %+v", report)
	}
	boxes, _ = svc.List(context.Background(), eventID)
	if len(boxes) != 0 {
		t.Fatalf("removed gameboxes still listed: %+v", boxes)
	}
	var ports int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM port_allocations WHERE event_id=$1`, eventID).Scan(&ports); err != nil {
		t.Fatalf("count ports: %v", err)
	}
	if ports != 0 {
		t.Fatalf("ports left allocated = %d", ports)
	}
	if fake.CreateCalls() != 1 {
		t.Fatalf("teardown created a container")
	}
	if _, err := fake.Inspect(context.Background(), Handle{ContainerID: box.ContainerID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("container still present: %v", err)
	}
}

func TestTeardownArchivedJobForcesRemove(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 47100, End: 47110})
	provisionOneBox(t, svc, eventID)
	if _, err := pool.Exec(context.Background(),
		`UPDATE events SET status='archived' WHERE id=$1`, eventID); err != nil {
		t.Fatalf("archive event: %v", err)
	}
	payload := []byte(`{"event_id":` + strconv.FormatInt(eventID, 10) + `,"remove":false}`)
	if err := svc.HandleTeardownJob(context.Background(), payload); err != nil {
		t.Fatalf("HandleTeardownJob: %v", err)
	}
	boxes, _ := svc.List(context.Background(), eventID)
	if len(boxes) != 0 {
		t.Fatalf("archived job did not remove gameboxes: %+v", boxes)
	}
}
```

- [ ] **Step 3: 写对账测试**

`internal/gamebox/service_reconcile_test.go`：

```go
package gamebox

import (
	"context"
	"testing"

	"github.com/decimo/shrike/internal/store/storetest"
)

func TestReconcileMarksMissingStoppedAndOrphans(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	seedTeam(t, pool, eventID, "Red", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 47200, End: 47210})
	if _, err := svc.Provision(context.Background(), eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	boxes, _ := svc.List(context.Background(), eventID)
	if len(boxes) != 2 {
		t.Fatalf("boxes = %d, want 2", len(boxes))
	}
	if err := fake.RemoveContainer(boxes[0].ContainerID); err != nil {
		t.Fatalf("remove container: %v", err)
	}
	if err := fake.Stop(context.Background(), Handle{ContainerID: boxes[1].ContainerID}); err != nil {
		t.Fatalf("stop container: %v", err)
	}

	report, err := svc.ReconcileEvent(context.Background(), eventID)
	if err != nil {
		t.Fatalf("ReconcileEvent: %v", err)
	}
	if report.Checked != 2 || report.Missing != 1 || report.Stopped != 1 {
		t.Fatalf("report = %+v, want checked=2 missing=1 stopped=1", report)
	}
	boxes, _ = svc.List(context.Background(), eventID)
	for _, box := range boxes {
		if box.ID == boxes[0].ID && box.Status != "error" {
			t.Fatalf("missing container box status = %q, want error", box.Status)
		}
	}
}

func TestReconcileFixesPortMismatch(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 47300, End: 47310})
	box := provisionOneBox(t, svc, eventID)

	newPort := int32(47305)
	if err := fake.SetHostPort(box.ContainerID, newPort); err != nil {
		t.Fatalf("set host port: %v", err)
	}
	report, err := svc.ReconcileEvent(context.Background(), eventID)
	if err != nil {
		t.Fatalf("ReconcileEvent: %v", err)
	}
	if len(report.PortMismatches) != 1 || report.PortMismatches[0].Actual != newPort {
		t.Fatalf("port mismatches = %+v", report.PortMismatches)
	}
	var dbPort int32
	if err := pool.QueryRow(context.Background(),
		`SELECT host_port FROM gameboxes WHERE id=$1`, box.ID).Scan(&dbPort); err != nil {
		t.Fatalf("load port: %v", err)
	}
	if dbPort != newPort {
		t.Fatalf("db port = %d, want %d", dbPort, newPort)
	}
	var allocated int32
	if err := pool.QueryRow(context.Background(),
		`SELECT port FROM port_allocations WHERE gamebox_id=$1`, box.ID).Scan(&allocated); err != nil {
		t.Fatalf("load allocation: %v", err)
	}
	if allocated != newPort {
		t.Fatalf("allocation = %d, want %d", allocated, newPort)
	}
}

func TestReconcileReportsOrphanContainers(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 47400, End: 47410})
	provisionOneBox(t, svc, eventID)
	orphanSpec := Spec{EventID: eventID, TeamID: 999, TargetID: 999, Image: "nginx:latest", InternalPort: 80}
	if _, err := fake.Create(context.Background(), orphanSpec); err != nil {
		t.Fatalf("create orphan: %v", err)
	}
	report, err := svc.ReconcileEvent(context.Background(), eventID)
	if err != nil {
		t.Fatalf("ReconcileEvent: %v", err)
	}
	if len(report.Orphans) != 1 {
		t.Fatalf("orphans = %v, want 1", report.Orphans)
	}
}

func TestReconcileMarksStaleCreatingAsError(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, targetID := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	svc := newTestService(pool, NewFake(), PortPool{Start: 47600, End: 47610})
	// Simulate a crash after BeginGameboxProvision but before container create.
	box := m2SeedGamebox(t, pool, eventID, targetID, "stale")
	if _, err := pool.Exec(context.Background(),
		`UPDATE gameboxes SET status='creating' WHERE id=$1`, box); err != nil {
		t.Fatalf("mark creating: %v", err)
	}
	report, err := svc.ReconcileEvent(context.Background(), eventID)
	if err != nil {
		t.Fatalf("ReconcileEvent: %v", err)
	}
	if report.Errors != 1 {
		t.Fatalf("report = %+v, want 1 error", report)
	}
	var status string
	if err := pool.QueryRow(context.Background(),
		`SELECT status FROM gameboxes WHERE id=$1`, box).Scan(&status); err != nil {
		t.Fatalf("load status: %v", err)
	}
	if status != "error" {
		t.Fatalf("stale status = %q, want error", status)
	}
}

func TestReconcileAllSkipsDraftEvents(t *testing.T) {
	pool := storetest.NewDB(t)
	draftID, _ := seedServiceEvent(t, pool, "draft")
	readyID, _ := seedServiceEvent(t, pool, "ready")
	seedTeam(t, pool, readyID, "Blue", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 47500, End: 47510})
	if _, err := svc.Provision(context.Background(), readyID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	report, err := svc.ReconcileAll(context.Background())
	if err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}
	if report.Checked != 1 {
		t.Fatalf("checked = %d, want 1 (draft skipped, ready reconciled)", report.Checked)
	}
	_ = draftID
}
```

- [ ] **Step 4: 实现重置、回收、对账与 job handler**

在 `internal/gamebox/service.go` 末尾追加：

```go
type ResetResult struct {
	GameboxID   int64  `json:"gamebox_id"`
	ContainerID string `json:"container_id"`
	HostPort    int32  `json:"host_port"`
	PortChanged bool   `json:"port_changed"`
	OldPort     *int32 `json:"old_port,omitempty"`
}

func (s *Service) Reset(ctx context.Context, gameboxID int64) (ResetResult, error) {
	gb, err := s.q.GetGamebox(ctx, gameboxID)
	if err != nil {
		return ResetResult{}, err
	}
	ev, err := s.q.GetEvent(ctx, gb.EventID)
	if err != nil {
		return ResetResult{}, err
	}
	if !CanReset(event.Status(ev.Status)) {
		return ResetResult{}, fmt.Errorf("%w: %s", ErrEventState, ev.Status)
	}

	// Claim the row before taking the event lock: a second concurrent reset
	// must see status=creating and fail with ErrBusy instead of queueing.
	claimed, err := s.q.BeginGameboxReset(ctx, gameboxID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ResetResult{}, ErrBusy
	}
	if err != nil {
		return ResetResult{}, err
	}

	unlock := s.lockEvent(claimed.EventID)
	defer unlock()

	ev, err = s.q.GetEvent(ctx, claimed.EventID)
	if err != nil {
		return ResetResult{}, err
	}
	if !CanReset(event.Status(ev.Status)) {
		return ResetResult{}, fmt.Errorf("%w: %s", ErrEventState, ev.Status)
	}
	current, err := s.q.GetGamebox(ctx, claimed.ID)
	if err != nil {
		return ResetResult{}, err
	}
	if current.Status == "removed" {
		return ResetResult{}, ErrEventState
	}
	tg, err := s.q.GetTarget(ctx, claimed.TargetID)
	if err != nil {
		return ResetResult{}, err
	}
	oldPort := int32From(claimed.HostPort)
	if claimed.ContainerID.Valid {
		handle := Handle{ContainerID: claimed.ContainerID.String, InternalPort: tg.InternalPort, HostPort: oldPort}
		if err := s.rt.Stop(ctx, handle); err != nil && !errors.Is(err, ErrNotFound) {
			s.failGamebox(gameboxID, err)
			return ResetResult{}, err
		}
		if err := s.rt.Remove(ctx, handle); err != nil && !errors.Is(err, ErrNotFound) {
			s.failGamebox(gameboxID, err)
			return ResetResult{}, err
		}
	}

	network, err := s.rt.EnsureNetwork(ctx, claimed.EventID)
	if err != nil {
		s.failGamebox(gameboxID, err)
		return ResetResult{}, err
	}
	if _, err := s.rt.EnsureImage(ctx, tg.Image); err != nil {
		s.failGamebox(gameboxID, err)
		return ResetResult{}, err
	}
	port, reused, err := s.ensurePort(ctx, claimed)
	if err != nil {
		s.failGamebox(gameboxID, err)
		return ResetResult{}, err
	}
	portChanged := oldPort > 0 && port != oldPort
	spec, err := buildSpec(claimed, tg, network, port)
	if err != nil {
		s.failGamebox(gameboxID, err)
		return ResetResult{}, err
	}
	handle, err := s.rt.Create(ctx, spec)
	if err != nil && isPortConflict(err) {
		newPort, allocErr := s.reallocatePort(ctx, claimed)
		if allocErr == nil {
			port = newPort
			portChanged = true
			spec.HostPort = newPort
			handle, err = s.rt.Create(ctx, spec)
		}
	}
	if err != nil {
		s.failGamebox(gameboxID, err)
		return ResetResult{}, err
	}
	fctx, cancelFinalize := finalizeContext()
	defer cancelFinalize()
	if err := s.q.SetGameboxRunning(fctx, db.SetGameboxRunningParams{
		ID: claimed.ID, ContainerID: handle.ContainerID, HostPort: handle.HostPort,
	}); err != nil {
		s.failGamebox(gameboxID, err)
		return ResetResult{}, err
	}
	result := ResetResult{
		GameboxID: claimed.ID, ContainerID: handle.ContainerID,
		HostPort: handle.HostPort, PortChanged: portChanged,
	}
	if oldPort > 0 {
		result.OldPort = &oldPort
	}
	s.audit(claimed.EventID, claimed.ID, "gamebox.reset", map[string]any{
		"old_container_id": textFrom(claimed.ContainerID),
		"new_container_id": handle.ContainerID,
		"old_port":         oldPort,
		"new_port":         handle.HostPort,
		"port_changed":     portChanged,
	})
	return result, nil
}

type TeardownReport struct {
	Checked int            `json:"checked"`
	Stopped int            `json:"stopped"`
	Removed int            `json:"removed"`
	Failed  int            `json:"failed"`
	Errors  []GameboxError `json:"errors,omitempty"`
}

func (s *Service) Teardown(ctx context.Context, eventID int64, remove bool) (TeardownReport, error) {
	unlock := s.lockEvent(eventID)
	defer unlock()

	var report TeardownReport
	boxes, err := s.q.ListGameboxesByEvent(ctx, eventID)
	if err != nil {
		return report, err
	}
	for _, gb := range boxes {
		report.Checked++
		if gb.ContainerID.Valid {
			handle := Handle{ContainerID: gb.ContainerID.String}
			var opErr error
			if remove {
				opErr = s.rt.Remove(ctx, handle)
			} else {
				opErr = s.rt.Stop(ctx, handle)
			}
			if opErr != nil && !errors.Is(opErr, ErrNotFound) {
				report.Failed++
				report.Errors = append(report.Errors, GameboxError{
					GameboxID: gb.ID, Error: opErr.Error(),
				})
				continue
			}
		}
		if remove {
			err := s.inTx(ctx, func(tx pgx.Tx) error {
				q := db.New(tx)
				if err := q.DeletePortAllocationsForGamebox(ctx, gb.ID); err != nil {
					return err
				}
				return q.SetGameboxRemoved(ctx, gb.ID)
			})
			if err != nil {
				report.Failed++
				report.Errors = append(report.Errors, GameboxError{GameboxID: gb.ID, Error: err.Error()})
				continue
			}
			report.Removed++
			continue
		}
		if err := s.q.MarkGameboxStopped(ctx, gb.ID); err != nil {
			report.Failed++
			report.Errors = append(report.Errors, GameboxError{GameboxID: gb.ID, Error: err.Error()})
			continue
		}
		report.Stopped++
	}
	if remove && report.Failed == 0 {
		if err := s.rt.RemoveNetwork(ctx, eventID); err != nil {
			s.log.Warn("remove event network failed", "event_id", eventID, "error", err)
		}
	}
	if report.Failed > 0 {
		return report, fmt.Errorf("gamebox: %d 个实例回收失败", report.Failed)
	}
	return report, nil
}

type PortMismatch struct {
	GameboxID int64 `json:"gamebox_id"`
	TargetID  int64 `json:"target_id"`
	DBPort    int32 `json:"db_port"`
	Actual    int32 `json:"actual_port"`
}

type ReconcileReport struct {
	Checked        int            `json:"checked"`
	Running        int            `json:"running"`
	Stopped        int            `json:"stopped"`
	Missing        int            `json:"missing"`
	Errors         int            `json:"errors"`
	Orphans        []string       `json:"orphans,omitempty"`
	PortMismatches []PortMismatch `json:"port_mismatches,omitempty"`
	Messages       []string       `json:"messages,omitempty"`
}

func (s *Service) ReconcileEvent(ctx context.Context, eventID int64) (ReconcileReport, error) {
	unlock := s.lockEvent(eventID)
	defer unlock()

	var report ReconcileReport
	boxes, err := s.q.ListGameboxesWithContainersByEvent(ctx, eventID)
	if err != nil {
		return report, err
	}
	seen := make(map[string]bool, len(boxes))
	for _, gb := range boxes {
		report.Checked++
		tg, err := s.q.GetTarget(ctx, gb.TargetID)
		if err != nil {
			report.Errors++
			report.Messages = append(report.Messages, "读取靶机失败: "+err.Error())
			continue
		}
		handle := Handle{
			ContainerID: gb.ContainerID.String, InternalPort: tg.InternalPort,
			HostPort: int32From(gb.HostPort),
		}
		st, err := s.rt.Inspect(ctx, handle)
		if errors.Is(err, ErrNotFound) {
			if err := s.q.SetGameboxError(ctx, db.SetGameboxErrorParams{
				ID: gb.ID, LastError: "容器不存在",
			}); err != nil {
				report.Errors++
			}
			report.Missing++
			continue
		}
		if err != nil {
			report.Errors++
			report.Messages = append(report.Messages, "检查容器失败: "+err.Error())
			continue
		}
		seen[st.ContainerID] = true
		if !st.Running {
			if err := s.q.MarkGameboxStopped(ctx, gb.ID); err != nil {
				report.Errors++
			}
			report.Stopped++
			continue
		}
		if st.HostPort > 0 && st.HostPort != int32From(gb.HostPort) {
			mismatch := PortMismatch{
				GameboxID: gb.ID, TargetID: gb.TargetID,
				DBPort: int32From(gb.HostPort), Actual: st.HostPort,
			}
			if err := s.reconcilePort(ctx, gb, st.HostPort); err != nil {
				report.Errors++
				report.Messages = append(report.Messages, "修复端口失败: "+err.Error())
			} else {
				report.PortMismatches = append(report.PortMismatches, mismatch)
			}
		}
		if err := s.q.SetGameboxRunning(ctx, db.SetGameboxRunningParams{
			ID: gb.ID, ContainerID: st.ContainerID, HostPort: st.HostPort,
		}); err != nil {
			report.Errors++
			continue
		}
		report.Running++
	}

	containers, err := s.rt.ListEventContainers(ctx, eventID)
	if err == nil {
		for _, c := range containers {
			if !seen[c.ID] {
				report.Orphans = append(report.Orphans, c.ID)
			}
		}
	}

	// A crash between BeginGameboxProvision/Reset and container creation leaves
	// a row in "creating" with no container id. It cannot be inspected, so
	// surface it as an error instead of letting it block future provisions.
	all, err := s.q.ListGameboxesByEvent(ctx, eventID)
	if err != nil {
		return report, err
	}
	for _, gb := range all {
		if gb.Status == "creating" && !gb.ContainerID.Valid {
			if err := s.q.SetGameboxError(ctx, db.SetGameboxErrorParams{
				ID: gb.ID, LastError: "创建中断，请重试",
			}); err != nil {
				report.Errors++
				continue
			}
			report.Errors++
			report.Messages = append(report.Messages, "实例 "+strconv.FormatInt(gb.ID, 10)+" 创建中断")
		}
	}
	return report, nil
}

func (s *Service) ReconcileAll(ctx context.Context) (ReconcileReport, error) {
	var total ReconcileReport
	events, err := s.q.ListEvents(ctx)
	if err != nil {
		return total, err
	}
	for _, ev := range events {
		switch event.Status(ev.Status) {
		case event.StatusReady, event.StatusRunning, event.StatusPaused, event.StatusFinished:
		default:
			continue
		}
		report, err := s.ReconcileEvent(ctx, ev.ID)
		if err != nil {
			total.Errors++
			total.Messages = append(total.Messages, "赛事 "+strconv.FormatInt(ev.ID, 10)+": "+err.Error())
			continue
		}
		total.Checked += report.Checked
		total.Running += report.Running
		total.Stopped += report.Stopped
		total.Missing += report.Missing
		total.Errors += report.Errors
		total.Orphans = append(total.Orphans, report.Orphans...)
		total.PortMismatches = append(total.PortMismatches, report.PortMismatches...)
		total.Messages = append(total.Messages, report.Messages...)
	}
	return total, nil
}

func (s *Service) reconcilePort(ctx context.Context, gb db.Gamebox, actual int32) error {
	if s.ports.Start > 0 && (actual < s.ports.Start || actual > s.ports.End) {
		return fmt.Errorf("实际端口 %d 不在端口池 %d-%d 内", actual, s.ports.Start, s.ports.End)
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		q := db.New(tx)
		if err := q.DeletePortAllocationsForGamebox(ctx, gb.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO port_allocations (port, event_id, gamebox_id) VALUES ($1,$2,$3)`,
			actual, gb.EventID, gb.ID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			`UPDATE gameboxes SET host_port=$2, updated_at=now() WHERE id=$1`, gb.ID, actual)
		return err
	})
}

func (s *Service) HandleProvisionJob(ctx context.Context, payload json.RawMessage) error {
	var p ProvisionPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if p.EventID <= 0 {
		return errors.New("gamebox.provision: 缺少 event_id")
	}
	_, err := s.Provision(ctx, p.EventID)
	return err
}

func (s *Service) HandleTeardownJob(ctx context.Context, payload json.RawMessage) error {
	var p TeardownPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if p.EventID <= 0 {
		return errors.New("gamebox.teardown: 缺少 event_id")
	}
	ev, err := s.q.GetEvent(ctx, p.EventID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	remove := p.Remove || ev.Status == string(event.StatusArchived)
	_, err = s.Teardown(ctx, p.EventID, remove)
	return err
}

func EnqueueTeardown(ctx context.Context, q *db.Queries, eventID int64, remove bool, runAt time.Time) (db.Job, error) {
	payload, err := json.Marshal(TeardownPayload{EventID: eventID, Remove: remove})
	if err != nil {
		return db.Job{}, err
	}
	kind := JobKindStop
	if remove {
		kind = JobKindTeardown
	}
	return q.EnqueueJob(ctx, db.EnqueueJobParams{
		Kind: kind, Payload: payload,
		RunAt:       pgtype.Timestamptz{Time: runAt.UTC(), Valid: true},
		MaxAttempts: 3,
	})
}
```

- [ ] **Step 5: 运行测试确认通过**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/gamebox -run 'TestReset|TestTeardown|TestReconcile' -v
```

Expected: PASS。

- [ ] **Step 6: 提交**

```bash
git add internal/gamebox internal/store
git commit -m "feat: reset, teardown and reconcile gameboxes"
```

---

### Task 8: Docker 预检探针

**Files:**
- Create: `internal/preflight/docker.go`
- Modify: `internal/preflight/preflight.go`
- Test: `internal/preflight/docker_test.go`
- Test: `internal/preflight/preflight_test.go`（追加 probe 用例）

**Interfaces:**
- Consumes: `gamebox.Runtime`、`checker.ForTarget`、`target.FromDB`、`db.Target`。
- Produces:
  - `preflight.Probe interface { CheckTarget(ctx context.Context, t db.Target) []Check }`
  - `preflight.DockerProbe{Runtime gamebox.Runtime; Host string; CheckerDir string; CheckTimeout time.Duration; PullTimeout time.Duration}`
  - `preflight.Runner` 新增字段 `Probe Probe`

- [ ] **Step 1: 写 Docker 探针测试**

`internal/preflight/docker_test.go`：

```go
package preflight

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/store/db"
)

func probeTarget(dir string) db.Target {
	return db.Target{
		ID: 1, EventID: 2, Name: "web", Image: "nginx:latest",
		InternalPort: 80, FlagDelivery: "file",
		FlagFilePath: pgtype.Text{String: "/flag", Valid: true},
		CheckerType:  "script",
		CheckerPath:  pgtype.Text{String: "check.sh", Valid: true},
		MemoryMb:     64, PidsLimit: 64, Enabled: true,
	}
}

func TestDockerProbeRunsSandboxAndChecker(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\necho \"$1\" >> \"$(dirname \"$0\")/calls.log\"\nexit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "check.sh"), []byte(script), 0o755); err != nil {
		t.Fatalf("write checker: %v", err)
	}
	fake := gamebox.NewFake()
	p := DockerProbe{Runtime: fake, Host: "127.0.0.1", CheckerDir: dir, CheckTimeout: time.Second}
	checks := p.CheckTarget(context.Background(), probeTarget(dir))
	for _, c := range checks {
		if !c.OK {
			t.Fatalf("probe check failed: %+v", c)
		}
	}
	if len(checks) < 3 {
		t.Fatalf("checks = %+v, want image/sandbox/check", checks)
	}
	log, err := os.ReadFile(filepath.Join(dir, "calls.log"))
	if err != nil {
		t.Fatalf("read calls log: %v", err)
	}
	if string(log) != "check\n" {
		t.Fatalf("checker calls = %q, want check", log)
	}
}

func TestDockerProbeInjectsFlagForCheckerDelivery(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\necho \"$1\" >> \"$(dirname \"$0\")/calls.log\"\nexit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "check.sh"), []byte(script), 0o755); err != nil {
		t.Fatalf("write checker: %v", err)
	}
	tg := probeTarget(dir)
	tg.FlagDelivery = "checker"
	tg.FlagFilePath = pgtype.Text{}
	p := DockerProbe{Runtime: gamebox.NewFake(), Host: "127.0.0.1", CheckerDir: dir, CheckTimeout: time.Second}
	checks := p.CheckTarget(context.Background(), tg)
	for _, c := range checks {
		if !c.OK {
			t.Fatalf("probe check failed: %+v", c)
		}
	}
	log, _ := os.ReadFile(filepath.Join(dir, "calls.log"))
	if string(log) != "put\ncheck\n" {
		t.Fatalf("checker calls = %q, want put then check", log)
	}
}

func TestDockerProbeReportsImageFailure(t *testing.T) {
	fake := gamebox.NewFake()
	fake.ImageErr = errors.New("pull denied")
	p := DockerProbe{Runtime: fake, Host: "127.0.0.1", CheckerDir: t.TempDir(), CheckTimeout: time.Second}
	checks := p.CheckTarget(context.Background(), probeTarget(""))
	if len(checks) != 1 || checks[0].OK {
		t.Fatalf("checks = %+v, want one failing image check", checks)
	}
}

func TestDockerProbeReportsContainerFailure(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "check.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write checker: %v", err)
	}
	fake := gamebox.NewFake()
	fake.CreateErr = errors.New("port unavailable")
	p := DockerProbe{Runtime: fake, Host: "127.0.0.1", CheckerDir: dir, CheckTimeout: time.Second}
	checks := p.CheckTarget(context.Background(), probeTarget(dir))
	last := checks[len(checks)-1]
	if last.OK {
		t.Fatalf("checks = %+v, want failing sandbox", checks)
	}
}

func TestDockerProbeReportsCheckerDown(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "check.sh"), []byte("#!/bin/sh\nexit 2\n"), 0o755); err != nil {
		t.Fatalf("write checker: %v", err)
	}
	p := DockerProbe{Runtime: gamebox.NewFake(), Host: "127.0.0.1", CheckerDir: dir, CheckTimeout: time.Second}
	checks := p.CheckTarget(context.Background(), probeTarget(dir))
	last := checks[len(checks)-1]
	if last.OK {
		t.Fatalf("checks = %+v, want failing check", checks)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
go test ./internal/preflight -run TestDockerProbe -v
```

Expected: FAIL（`DockerProbe` 未定义）。

- [ ] **Step 3: 给 Runner 增加 Probe**

`internal/preflight/preflight.go` 修改：

```go
type Probe interface {
	CheckTarget(ctx context.Context, t db.Target) []Check
}

type Runner struct {
	Queries        *db.Queries
	CheckerDir     string
	PublicHost     string
	ValidateTarget func(db.Target) []FieldError
	Probe          Probe
}
```

在 `Run` 的靶机循环里，校验通过后追加：

```go
		if len(fieldErrs) > 0 {
			checks = append(checks, Check{
				Name:    "target:" + t.Name,
				OK:      false,
				Message: fieldErrs[0].Field + ": " + fieldErrs[0].Message,
			})
		} else {
			checks = append(checks, Check{Name: "target:" + t.Name, OK: true, Message: "ok"})
			if r.Probe != nil {
				checks = append(checks, r.Probe.CheckTarget(ctx, t)...)
			}
		}
```

- [ ] **Step 4: 实现 DockerProbe**

`internal/preflight/docker.go`：

```go
package preflight

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/decimo/shrike/internal/checker"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/target"
)

type DockerProbe struct {
	Runtime      gamebox.Runtime
	Host         string
	CheckerDir   string
	CheckTimeout time.Duration
	PullTimeout  time.Duration
}

func (p DockerProbe) CheckTarget(ctx context.Context, t db.Target) []Check {
	if p.Runtime == nil {
		return []Check{{Name: "target:" + t.Name + ":docker", OK: false, Message: "Docker 运行时未配置"}}
	}
	if p.Host == "" {
		return []Check{{Name: "target:" + t.Name + ":host", OK: false, Message: "PUBLIC_HOST 未配置"}}
	}
	name := "target:" + t.Name
	pullTimeout := p.PullTimeout
	if pullTimeout <= 0 {
		pullTimeout = 5 * time.Minute
	}
	pullCtx, cancel := context.WithTimeout(ctx, pullTimeout)
	digest, err := p.Runtime.EnsureImage(pullCtx, t.Image)
	cancel()
	if err != nil {
		return []Check{{Name: name + ":image", OK: false, Message: err.Error()}}
	}
	checks := []Check{{Name: name + ":image", OK: true, Message: shortDigest(digest)}}

	network, err := p.Runtime.EnsureNetwork(ctx, t.EventID)
	if err != nil {
		return append(checks, Check{Name: name + ":network", OK: false, Message: err.Error()})
	}
	in := target.FromDB(t)
	flag := randomFlag()
	spec := gamebox.Spec{
		EventID: t.EventID, TargetID: t.ID, Image: t.Image,
		InternalPort: t.InternalPort, HostPort: 0, Env: in.Env,
		CPULimit: in.CPULimit, MemoryMB: int64(t.MemoryMb), PIDsLimit: int64(t.PidsLimit),
		NetworkName: network, Preflight: true,
		Name: fmt.Sprintf("awd-preflight-%d-%s", t.ID, randomHex(4)),
	}
	handle, err := p.Runtime.Create(ctx, spec)
	if err != nil {
		return append(checks, Check{Name: name + ":sandbox", OK: false, Message: err.Error()})
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = p.Runtime.Remove(cleanup, handle)
	}()
	state, err := waitRunning(ctx, p.Runtime, handle, 15*time.Second)
	if err != nil {
		return append(checks, Check{Name: name + ":sandbox", OK: false, Message: withLogs(ctx, p.Runtime, handle, err.Error())})
	}
	checks = append(checks, Check{
		Name: name + ":sandbox", OK: true,
		Message: fmt.Sprintf("临时容器 %s 端口 %d", shortID(handle.ContainerID), state.HostPort),
	})

	if t.FlagDelivery == "file" {
		if !t.FlagFilePath.Valid || t.FlagFilePath.String == "" {
			return append(checks, Check{Name: name + ":flag", OK: false, Message: "缺少 flag_file_path"})
		}
		if err := p.Runtime.WriteFile(ctx, handle, t.FlagFilePath.String, []byte(flag+"\n")); err != nil {
			return append(checks, Check{Name: name + ":flag", OK: false, Message: err.Error()})
		}
		checks = append(checks, Check{Name: name + ":flag", OK: true, Message: "已写入 Flag 文件"})
	}

	chk, err := checker.ForTarget(t, p.CheckerDir)
	if err != nil {
		return append(checks, Check{Name: name + ":checker", OK: false, Message: err.Error()})
	}
	inInput := checker.Input{
		Host: p.Host, Port: int(state.HostPort), TeamID: 0, TeamName: "preflight",
		TargetName: t.Name, Round: 0, Flag: flag, Timeout: p.checkTimeout(),
	}
	if t.FlagDelivery == "checker" {
		if err := chk.Put(ctx, inInput); err != nil {
			return append(checks, Check{Name: name + ":put", OK: false, Message: err.Error()})
		}
		checks = append(checks, Check{Name: name + ":put", OK: true, Message: "Checker 已注入 Flag"})
	}
	res := chk.Check(ctx, inInput)
	msg := fmt.Sprintf("%s: %s", res.Status, res.Message)
	if res.Status != checker.StatusOK {
		msg = withLogs(ctx, p.Runtime, handle, msg)
	}
	checks = append(checks, Check{
		Name: name + ":check", OK: res.Status == checker.StatusOK, Message: msg,
	})
	return checks
}

func (p DockerProbe) checkTimeout() time.Duration {
	if p.CheckTimeout > 0 {
		return p.CheckTimeout
	}
	return 10 * time.Second
}

func withLogs(ctx context.Context, rt gamebox.Runtime, handle gamebox.Handle, message string) string {
	logCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := rt.Logs(logCtx, handle, 20)
	if err != nil || strings.TrimSpace(out) == "" {
		return message
	}
	out = strings.TrimSpace(out)
	if len(out) > 1024 {
		out = out[len(out)-1024:]
	}
	return message + "；日志尾部: " + out
}

func waitRunning(ctx context.Context, rt gamebox.Runtime, handle gamebox.Handle, timeout time.Duration) (gamebox.State, error) {
	deadline := time.Now().Add(timeout)
	for {
		state, err := rt.Inspect(ctx, handle)
		if err != nil {
			return state, err
		}
		if state.Running {
			return state, nil
		}
		if state.Status == "exited" || state.Status == "dead" {
			return state, fmt.Errorf("容器已退出（状态 %s，exit %d）", state.Status, state.ExitCode)
		}
		if time.Now().After(deadline) {
			return state, fmt.Errorf("容器在 %s 内未进入运行状态", timeout)
		}
		select {
		case <-ctx.Done():
			return state, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func randomFlag() string {
	return "flag{" + randomHex(16) + "}"
}

func randomHex(n int) string {
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(raw)
}

func shortDigest(digest string) string {
	if len(digest) > 19 {
		return digest[:19]
	}
	return digest
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
```

- [ ] **Step 5: 写 Runner 集成探针测试**

在 `internal/preflight/preflight_test.go` 追加：

```go
type stubProbe struct {
	checks []Check
}

func (s stubProbe) CheckTarget(context.Context, db.Target) []Check { return s.checks }

func TestRunnerIncludesProbeChecks(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name, screen_token) VALUES ('probe', 'tok') RETURNING id`).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO targets (event_id, name, image, internal_port) VALUES ($1,'web','nginx:latest',80)`,
		eventID); err != nil {
		t.Fatalf("insert target: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO teams (event_id, name, invite_code, status) VALUES ($1,'Blue','inv','approved')`,
		eventID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	runner := Runner{
		Queries: q, PublicHost: "127.0.0.1",
		ValidateTarget: func(db.Target) []FieldError { return nil },
		Probe: stubProbe{checks: []Check{
			{Name: "target:web:image", OK: true, Message: "sha256:fake"},
			{Name: "target:web:check", OK: false, Message: "down"},
		}},
	}
	checks, err := runner.Run(ctx, eventID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if AllOK(checks) {
		t.Fatalf("report should fail because probe check is down: %+v", checks)
	}
	seen := map[string]bool{}
	for _, c := range checks {
		seen[c.Name] = true
	}
	if !seen["target:web:image"] || !seen["target:web:check"] {
		t.Fatalf("probe checks missing: %v", seen)
	}
}
```

确认 `preflight_test.go` 已经 import `context`、`storetest`、`db`；缺哪个补哪个。

- [ ] **Step 6: 运行测试确认通过**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/preflight -v
```

Expected: PASS。

- [ ] **Step 7: 提交**

```bash
git add internal/preflight
git commit -m "feat: add docker smoke checks to preflight"
```

---

### Task 9: 管理 API、生命周期副作用与端到端流程

**Files:**
- Create: `internal/httpapi/gameboxes.go`
- Test: `internal/httpapi/gameboxes_test.go`
- Test: `internal/httpapi/m2_flow_test.go`
- Modify: `internal/httpapi/handlers.go`
- Modify: `internal/httpapi/router.go`
- Modify: `internal/httpapi/event_lock.go`
- Modify: `internal/httpapi/event_admin.go`
- Test: `internal/httpapi/router_test.go`（追加超时路径测试）

**Interfaces:**
- Consumes: `gamebox.Service`、`gamebox.EnqueueProvision`、`gamebox.EnqueueTeardown`、`gamebox.JobKind*`、`worker`（仅测试）。
- Produces:
  - `GET /api/admin/events/{id}/gameboxes`
  - `POST /api/admin/events/{id}/gameboxes/provision` → `202 {"job_id":...}`
  - `POST /api/admin/events/{id}/gameboxes/reconcile`
  - `POST /api/admin/gameboxes/{id}/reset`
  - `httpapi.Deps.Gameboxes *gamebox.Service`
  - 生命周期副作用：`start` 入队 provision、`finish` 入队延迟 stop、`archive` 取消在途任务并入队 remove

- [ ] **Step 1: 写 API 与生命周期测试**

`internal/httpapi/gameboxes_test.go`：

```go
package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/preflight"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
	"github.com/decimo/shrike/internal/worker"
)

type gameboxTestEnv struct {
	pool *pgxpool.Pool
	q    *db.Queries
	h    http.Handler
	svc  *gamebox.Service
	fake *gamebox.Fake
}

func newGameboxTestEnv(t *testing.T) gameboxTestEnv {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	fake := gamebox.NewFake()
	svc := gamebox.NewService(gamebox.ServiceConfig{
		Pool: pool, Runtime: fake, Ports: gamebox.PortPool{Start: 48000, End: 48020},
		Concurrency: 2, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	h := New(Deps{
		Cfg:       config.Config{AppEnv: "development", PublicHost: "127.0.0.1"},
		Pool:      pool,
		Queries:   q,
		Gameboxes: svc,
		Preflight: preflight.Runner{Queries: q, PublicHost: "127.0.0.1"},
	})
	return gameboxTestEnv{pool: pool, q: q, h: h, svc: svc, fake: fake}
}

func (e gameboxTestEnv) drainJobs(t *testing.T) {
	t.Helper()
	w := worker.New(worker.Config{
		Pool: e.pool, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		ID: "test", PollInterval: time.Millisecond, Concurrency: 1,
		Handlers: map[string]worker.Handler{
			gamebox.JobKindProvision: e.svc.HandleProvisionJob,
			gamebox.JobKindStop:      e.svc.HandleTeardownJob,
			gamebox.JobKindTeardown:  e.svc.HandleTeardownJob,
		},
	})
	for i := 0; i < 50; i++ {
		done, err := w.ProcessOne(context.Background())
		if err != nil {
			t.Fatalf("process job: %v", err)
		}
		if !done {
			return
		}
	}
	t.Fatalf("jobs did not drain")
}

func seedReadyEvent(t *testing.T, e gameboxTestEnv, teams int) (eventID int64, token, csrf string) {
	t.Helper()
	token, csrf, _ = newTestUserSession(t, e.pool, e.q, "root", "platform_admin")
	created := createTestEvent(t, e.h, token, csrf, map[string]any{"name": "M2 验收赛"})
	path := eventPath(created.ID)
	for i := 0; i < teams; i++ {
		insertTestTeam(t, e.pool, created.ID, "Team "+strconv.Itoa(i), "inv-"+strconv.Itoa(i), "approved")
	}
	insertTestTarget(t, e.pool, created.ID, "web", true)
	if _, err := e.pool.Exec(context.Background(),
		`UPDATE events SET status='ready' WHERE id=$1`, created.ID); err != nil {
		t.Fatalf("mark ready: %v", err)
	}
	return created.ID, token, csrf
}

func listGameboxesJSON(t *testing.T, e gameboxTestEnv, eventID int64, token string) []gamebox.GameboxView {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet,
		"/api/admin/events/"+strconv.FormatInt(eventID, 10)+"/gameboxes", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list gameboxes status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Gameboxes []gamebox.GameboxView `json:"gameboxes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode gameboxes: %v body = %s", err, rec.Body.String())
	}
	return body.Gameboxes
}

func TestGameboxProvisionResetAndReconcileAPI(t *testing.T) {
	e := newGameboxTestEnv(t)
	eventID, token, csrf := seedReadyEvent(t, e, 2)
	path := eventPath(eventID)

	rec := postJSONCSRF(t, e.h, path+"/gameboxes/provision", token, csrf, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("provision status = %d body = %s", rec.Code, rec.Body.String())
	}
	e.drainJobs(t)
	boxes := listGameboxesJSON(t, e, eventID, token)
	if len(boxes) != 2 {
		t.Fatalf("gameboxes = %d, want 2", len(boxes))
	}
	for _, box := range boxes {
		if box.Status != "running" || box.HostPort == nil {
			t.Fatalf("gamebox = %+v", box)
		}
	}

	before := boxes[0]
	rec = postJSONCSRF(t, e.h, "/api/admin/gameboxes/"+strconv.FormatInt(before.ID, 10)+"/reset", token, csrf, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("reset status = %d body = %s", rec.Code, rec.Body.String())
	}
	var reset gamebox.ResetResult
	if err := json.Unmarshal(rec.Body.Bytes(), &reset); err != nil {
		t.Fatalf("decode reset: %v", err)
	}
	if reset.ContainerID == before.ContainerID || reset.PortChanged {
		t.Fatalf("reset result = %+v, before = %+v", reset, before)
	}

	rec = postJSONCSRF(t, e.h, path+"/gameboxes/reconcile", token, csrf, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("reconcile status = %d body = %s", rec.Code, rec.Body.String())
	}
}

func TestGameboxAPIRBAC(t *testing.T) {
	e := newGameboxTestEnv(t)
	eventID, token, csrf := seedReadyEvent(t, e, 1)
	if rec := postJSONCSRF(t, e.h, eventPath(eventID)+"/gameboxes/provision", token, csrf, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("provision status = %d body = %s", rec.Code, rec.Body.String())
	}
	e.drainJobs(t)
	boxes := listGameboxesJSON(t, e, eventID, token)
	if len(boxes) != 1 {
		t.Fatalf("gameboxes = %d, want 1", len(boxes))
	}

	refToken, refCSRF, refID := newTestUserSession(t, e.pool, e.q, "ref", "user")
	if _, err := e.pool.Exec(context.Background(),
		`INSERT INTO event_staff (event_id, user_id, role) VALUES ($1,$2,'referee')`,
		eventID, refID); err != nil {
		t.Fatalf("add referee: %v", err)
	}
	rec := postJSONCSRF(t, e.h, "/api/admin/gameboxes/"+strconv.FormatInt(boxes[0].ID, 10)+"/reset", refToken, refCSRF, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("referee reset status = %d body = %s", rec.Code, rec.Body.String())
	}

	memberToken, _, _ := newTestUserSession(t, e.pool, e.q, "outsider", "user")
	req := httptest.NewRequest(http.MethodGet,
		"/api/admin/events/"+strconv.FormatInt(eventID, 10)+"/gameboxes", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: memberToken})
	rec = httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("outsider list status = %d body = %s", rec.Code, rec.Body.String())
	}
}

func TestTransitionEnqueuesLifecycleJobs(t *testing.T) {
	e := newGameboxTestEnv(t)
	eventID, token, csrf := seedReadyEvent(t, e, 1)
	path := eventPath(eventID)

	rec := postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "start"})
	if rec.Code != http.StatusOK {
		t.Fatalf("start status = %d body = %s", rec.Code, rec.Body.String())
	}
	var provisionJobs int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM jobs WHERE kind='gamebox.provision' AND (payload->>'event_id')::bigint=$1`,
		eventID).Scan(&provisionJobs); err != nil {
		t.Fatalf("count provision jobs: %v", err)
	}
	if provisionJobs != 1 {
		t.Fatalf("provision jobs = %d, want 1", provisionJobs)
	}
	e.drainJobs(t)
	if boxes := listGameboxesJSON(t, e, eventID, token); len(boxes) != 1 || boxes[0].Status != "running" {
		t.Fatalf("started gameboxes = %+v", boxes)
	}

	rec = postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "finish"})
	if rec.Code != http.StatusOK {
		t.Fatalf("finish status = %d body = %s", rec.Code, rec.Body.String())
	}
	var payload []byte
	if err := e.pool.QueryRow(context.Background(),
		`SELECT payload FROM jobs WHERE kind='gamebox.stop' AND (payload->>'event_id')::bigint=$1 ORDER BY id DESC LIMIT 1`,
		eventID).Scan(&payload); err != nil {
		t.Fatalf("load teardown job: %v", err)
	}
	var teardown gamebox.TeardownPayload
	if err := json.Unmarshal(payload, &teardown); err != nil {
		t.Fatalf("decode teardown payload: %v", err)
	}
	if teardown.Remove {
		t.Fatalf("finish teardown payload = %+v, want remove=false", teardown)
	}
	// The delayed stop job must not run immediately; archive cancels it and
	// enqueues an immediate remove job.
	rec = postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "archive"})
	if rec.Code != http.StatusOK {
		t.Fatalf("archive status = %d body = %s", rec.Code, rec.Body.String())
	}
	e.drainJobs(t)
	if boxes := listGameboxesJSON(t, e, eventID, token); len(boxes) != 0 {
		t.Fatalf("archived gameboxes still visible: %+v", boxes)
	}
	var ports int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM port_allocations WHERE event_id=$1`, eventID).Scan(&ports); err != nil {
		t.Fatalf("count ports: %v", err)
	}
	if ports != 0 {
		t.Fatalf("archived ports = %d, want 0", ports)
	}
}

func TestRevertDraftRequiresReclaimedGameboxes(t *testing.T) {
	e := newGameboxTestEnv(t)
	eventID, token, csrf := seedReadyEvent(t, e, 1)
	path := eventPath(eventID)
	if rec := postJSONCSRF(t, e.h, path+"/gameboxes/provision", token, csrf, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("provision status = %d", rec.Code)
	}
	e.drainJobs(t)

	rec := postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "revert_draft"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("revert draft status = %d body = %s", rec.Code, rec.Body.String())
	}
}
```

- [ ] **Step 2: 写完整 M2 流程测试**

`internal/httpapi/m2_flow_test.go`：

```go
package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/decimo/shrike/internal/gamebox"
)

// TestM2Flow walks create → target → import → preflight → ready → provision →
// reset → start → finish → archive through the real router, real database and
// fake Docker runtime.
func TestM2Flow(t *testing.T) {
	e := newGameboxTestEnv(t)
	token, csrf, _ := newTestUserSession(t, e.pool, e.q, "root", "platform_admin")
	created := createTestEvent(t, e.h, token, csrf, map[string]any{"name": "M2 Flow"})
	path := eventPath(created.ID)

	rec := postJSONCSRF(t, e.h, path+"/targets", token, csrf, map[string]any{
		"name": "web", "image": "nginx:latest", "internal_port": 80,
		"flag_delivery": "none", "checker_type": "builtin_http",
		"checker_config": map[string]any{
			"url": "http://{host}:{port}/", "method": "GET",
			"expected_status": []int{200}, "timeout_ms": 1000,
		},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create target status = %d body = %s", rec.Code, rec.Body.String())
	}

	const roster = importCSVHeader +
		"Blue Team,CS,alice,\n" +
		"Red Team,EE,bob,\n"
	rec = postCSV(t, e.h, path+"/teams/import", token, csrf, "text/csv", roster)
	if rec.Code != http.StatusCreated {
		t.Fatalf("import status = %d body = %s", rec.Code, rec.Body.String())
	}

	for _, step := range []struct{ action, status string }{
		{"preflight", "preflight"},
		{"ready", "ready"},
	} {
		rec = postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": step.action})
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d body = %s", step.action, rec.Code, rec.Body.String())
		}
		var ev eventJSON
		if err := json.Unmarshal(rec.Body.Bytes(), &ev); err != nil {
			t.Fatalf("decode event: %v", err)
		}
		if ev.Status != step.status {
			t.Fatalf("%s status = %q, want %q", step.action, ev.Status, step.status)
		}
	}

	rec = postJSONCSRF(t, e.h, path+"/gameboxes/provision", token, csrf, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("provision status = %d body = %s", rec.Code, rec.Body.String())
	}
	e.drainJobs(t)
	boxes := listGameboxesJSON(t, e, created.ID, token)
	if len(boxes) != 2 {
		t.Fatalf("gameboxes = %d, want 2", len(boxes))
	}

	rec = postJSONCSRF(t, e.h, "/api/admin/gameboxes/"+strconv.FormatInt(boxes[0].ID, 10)+"/reset", token, csrf, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("reset status = %d body = %s", rec.Code, rec.Body.String())
	}
	var reset gamebox.ResetResult
	if err := json.Unmarshal(rec.Body.Bytes(), &reset); err != nil {
		t.Fatalf("decode reset: %v", err)
	}
	if reset.PortChanged {
		t.Fatalf("reset changed the port: %+v", reset)
	}
	createdContainers := e.fake.CreateCalls()

	if rec := postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "start"}); rec.Code != http.StatusOK {
		t.Fatalf("start status = %d body = %s", rec.Code, rec.Body.String())
	}
	e.drainJobs(t)
	if got := e.fake.CreateCalls(); got != createdContainers {
		t.Fatalf("start re-provisioned containers: create calls %d -> %d", createdContainers, got)
	}

	for _, action := range []string{"finish", "archive"} {
		if rec := postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": action}); rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d body = %s", action, rec.Code, rec.Body.String())
		}
	}
	e.drainJobs(t)
	if boxes := listGameboxesJSON(t, e, created.ID, token); len(boxes) != 0 {
		t.Fatalf("archived gameboxes = %+v", boxes)
	}
	var ports int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM port_allocations WHERE event_id=$1`, created.ID).Scan(&ports); err != nil {
		t.Fatalf("count ports: %v", err)
	}
	if ports != 0 {
		t.Fatalf("ports left = %d", ports)
	}
	var auditCount int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_logs WHERE event_id=$1 AND action IN ('gamebox.created','gamebox.reset')`,
		created.ID).Scan(&auditCount); err != nil {
		t.Fatalf("count audit: %v", err)
	}
	if auditCount < 3 {
		t.Fatalf("audit rows = %d, want >= 3", auditCount)
	}
}
```

`m2_flow_test.go` 需要 import `strconv`；`eventJSON`、`importCSVHeader`、`postCSV` 来自现有 M1 测试文件。

- [ ] **Step 3: 运行测试确认失败**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run 'TestGamebox|TestTransitionEnqueues|TestRevertDraft|TestM2Flow' -v
```

Expected: FAIL（`Deps.Gameboxes`、路由与 handler 未定义）。

- [ ] **Step 4: 接入 service 与路由**

`internal/httpapi/handlers.go`：

```go
type Handlers struct {
	cfg  config.Config
	log  *slog.Logger
	pool *pgxpool.Pool
	q    *db.Queries

	preflight preflight.Runner
	gameboxes *gamebox.Service
	...
}
```

`newHandlers` 增加 `gameboxes: deps.Gameboxes`。

`internal/httpapi/router.go` 的 `Deps` 增加：

```go
	Gameboxes *gamebox.Service
```

在 `/admin` 路由组追加：

```go
			r.Get("/events/{id}/gameboxes", h.requireSession(h.listGameboxes))
			r.Post("/events/{id}/gameboxes/provision", h.requireSession(h.provisionGameboxes))
			r.Post("/events/{id}/gameboxes/reconcile", h.requireSession(h.reconcileGameboxes))
			r.Post("/gameboxes/{id}/reset", h.requireSession(h.resetGamebox))
```

把全局 `r.Use(middleware.Timeout(30 * time.Second))` 替换为：

```go
	r.Use(withRequestTimeouts)
```

并在文件末尾添加：

```go
func withRequestTimeouts(next http.Handler) http.Handler {
	fast := middleware.Timeout(30 * time.Second)(next)
	long := middleware.Timeout(10 * time.Minute)(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isLongRunningAPI(r.URL.Path) {
			long.ServeHTTP(w, r)
			return
		}
		fast.ServeHTTP(w, r)
	})
}

func isLongRunningAPI(path string) bool {
	return strings.HasSuffix(path, "/preflight") || strings.HasSuffix(path, "/transition")
}
```

`router_test.go` 追加：

```go
func TestIsLongRunningAPI(t *testing.T) {
	cases := map[string]bool{
		"/api/admin/events/1/preflight":   true,
		"/api/admin/events/1/transition":  true,
		"/api/admin/events/1/targets":     false,
		"/api/admin/events/1/gameboxes":   false,
		"/screen":                         false,
	}
	for path, want := range cases {
		if got := isLongRunningAPI(path); got != want {
			t.Fatalf("isLongRunningAPI(%q) = %v, want %v", path, got, want)
		}
	}
}
```

- [ ] **Step 5: 实现 gamebox handlers**

`internal/httpapi/gameboxes.go`：

```go
package httpapi

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/gamebox"
)

type gameboxesResponse struct {
	Gameboxes []gamebox.GameboxView `json:"gameboxes"`
	Counts    map[string]int        `json:"counts"`
}

func gameboxIDParam(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "bad_id", "实例 ID 不合法")
		return 0, false
	}
	return id, true
}

func (h *Handlers) listGameboxes(w http.ResponseWriter, r *http.Request) {
	eventID, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, eventID, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	if h.gameboxes == nil {
		h.log.Error("gamebox service not configured")
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	boxes, err := h.gameboxes.List(r.Context(), eventID)
	if err != nil {
		h.log.Error("list gameboxes failed", "event_id", eventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	counts := map[string]int{"pending": 0, "creating": 0, "running": 0, "stopped": 0, "error": 0, "removed": 0}
	for _, box := range boxes {
		counts[box.Status]++
	}
	writeJSON(w, http.StatusOK, gameboxesResponse{Gameboxes: boxes, Counts: counts})
}

func (h *Handlers) provisionGameboxes(w http.ResponseWriter, r *http.Request) {
	eventID, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, eventID, eventRolePlatformRoot, eventRoleAdmin) {
		return
	}
	ev, err := h.q.GetEvent(r.Context(), eventID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
			return
		}
		h.log.Error("get event failed", "event_id", eventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if !gamebox.CanProvision(event.Status(ev.Status)) {
		writeError(w, http.StatusConflict, "event_not_provisionable", "当前赛事状态不能拉起靶机")
		return
	}
	job, err := gamebox.EnqueueProvision(r.Context(), h.q, eventID)
	if err != nil {
		h.log.Error("enqueue provision job failed", "event_id", eventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, eventID, "gamebox.provision_requested", map[string]any{"job_id": job.ID})
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": job.ID, "status": "queued"})
}

func (h *Handlers) reconcileGameboxes(w http.ResponseWriter, r *http.Request) {
	eventID, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, eventID, eventRolePlatformRoot, eventRoleAdmin) {
		return
	}
	if h.gameboxes == nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	report, err := h.gameboxes.ReconcileEvent(r.Context(), eventID)
	if err != nil {
		h.log.Error("reconcile gameboxes failed", "event_id", eventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, eventID, "gamebox.reconciled", map[string]any{
		"checked": report.Checked, "missing": report.Missing, "errors": report.Errors,
		"orphans": len(report.Orphans),
	})
	writeJSON(w, http.StatusOK, report)
}

func (h *Handlers) resetGamebox(w http.ResponseWriter, r *http.Request) {
	gameboxID, ok := gameboxIDParam(w, r)
	if !ok {
		return
	}
	if h.gameboxes == nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	gb, err := h.q.GetGamebox(r.Context(), gameboxID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "gamebox_not_found", "实例不存在")
			return
		}
		h.log.Error("get gamebox failed", "gamebox_id", gameboxID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if !h.requireEventRole(w, r, gb.EventID, eventRolePlatformRoot, eventRoleAdmin) {
		return
	}
	result, err := h.gameboxes.Reset(r.Context(), gameboxID)
	switch {
	case errors.Is(err, gamebox.ErrBusy):
		writeError(w, http.StatusConflict, "gamebox_busy", "实例正在创建或重置，请稍后再试")
		return
	case errors.Is(err, gamebox.ErrEventState):
		writeError(w, http.StatusConflict, "event_not_resettable", "当前赛事状态不能重置实例")
		return
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusNotFound, "gamebox_not_found", "实例不存在")
		return
	case err != nil:
		h.log.Error("reset gamebox failed", "gamebox_id", gameboxID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, gb.EventID, "gamebox.reset_requested", map[string]any{
		"gamebox_id": gameboxID, "port_changed": result.PortChanged, "host_port": result.HostPort,
	})
	writeJSON(w, http.StatusOK, result)
}
```

- [ ] **Step 6: 生命周期副作用**

`internal/httpapi/event_lock.go` 追加：

```go
// lockEventRowForUpdate locks the event row and returns its full row so the
// transition handler can read rules before enqueueing lifecycle jobs.
func lockEventRowForUpdate(ctx context.Context, tx pgx.Tx, eventID int64) (db.Event, error) {
	var id int64
	if err := tx.QueryRow(ctx, `SELECT id FROM events WHERE id=$1 FOR UPDATE`, eventID).Scan(&id); err != nil {
		return db.Event{}, err
	}
	return db.New(tx).GetEvent(ctx, eventID)
}
```

`event_lock.go` 需要新增 `db` import。

`internal/httpapi/event_admin.go` 的 `transitionEvent` 修改：

1. 把 `status, err := lockEventForUpdate(...)` 替换为：

```go
	ev, err := lockEventRowForUpdate(r.Context(), tx, id)
	if err != nil {
		h.writeEventLockError(w, id, err)
		return
	}
	current := event.Status(ev.Status)
```

2. 在 `next, allowed := event.Next(current, action)` 与非法跃迁检查之后，加入：

```go
	if action == event.ActionRevertDraft {
		count, err := db.New(tx).CountActiveGameboxesByEvent(r.Context(), id)
		if err != nil {
			h.log.Error("count gameboxes failed", "event_id", id, "error", err)
			writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		if count > 0 {
			writeError(w, http.StatusConflict, "gameboxes_exist", "请先回收靶机再退回草稿")
			return
		}
	}
```

3. 在 `UpdateEventStatus` 的 rows 检查之后、`tx.Commit` 之前加入：

```go
	if err := h.enqueueLifecycleJobs(r.Context(), tx, ev, action); err != nil {
		h.log.Error("enqueue lifecycle jobs failed", "event_id", id, "action", action, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
```

4. 文件末尾添加：

```go
func (h *Handlers) enqueueLifecycleJobs(ctx context.Context, tx pgx.Tx, ev db.Event, action event.Action) error {
	q := db.New(tx)
	switch action {
	case event.ActionStart:
		_, err := gamebox.EnqueueProvision(ctx, q, ev.ID)
		return err
	case event.ActionFinish:
		rules, err := event.ParseRules(ev.Rules)
		if err != nil {
			rules = event.DefaultRules()
		}
		runAt := time.Now().UTC().Add(time.Duration(rules.TeardownDelaySeconds) * time.Second)
		_, err = gamebox.EnqueueTeardown(ctx, q, ev.ID, false, runAt)
		return err
	case event.ActionArchive:
		count, err := q.CountActiveGameboxesByEvent(ctx, ev.ID)
		if err != nil {
			return err
		}
		if _, err := q.CancelPendingJobsForEvent(ctx, ev.ID); err != nil {
			return err
		}
		if count == 0 {
			return nil
		}
		_, err = gamebox.EnqueueTeardown(ctx, q, ev.ID, true, time.Now().UTC())
		return err
	}
	return nil
}
```

`event_admin.go` 需要新增 `context` 与 `gamebox` import（`context` 可能已因 `runPreflight` 签名没有使用；以编译器为准）。

5. `deleteEvent` 在 audit 前加入：

```go
	count, err := h.q.CountActiveGameboxesByEvent(r.Context(), id)
	if err != nil {
		h.log.Error("count gameboxes failed", "event_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if count > 0 {
		writeError(w, http.StatusConflict, "gameboxes_exist", "请先回收靶机再删除赛事")
		return
	}
```

- [ ] **Step 7: 运行测试确认通过**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run 'TestGamebox|TestTransitionEnqueues|TestRevertDraft|TestM2Flow|TestIsLongRunning' -v
```

Expected: PASS。

- [ ] **Step 8: 跑 M1 回归**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -v
```

Expected: PASS（`Preflight.Probe` 为 nil 时 M1 流程不变）。

- [ ] **Step 9: 提交**

```bash
git add internal/httpapi
git commit -m "feat: expose gamebox provisioning, reset and reconcile APIs"
```

---

### Task 10: 运行时装配、配置、doctor、文档与验收

**Files:**
- Modify: `Dockerfile`
- Modify: `deploy/docker-compose.yml`
- Modify: `deploy/.env.example`
- Modify: `cmd/server/main.go`
- Modify: `internal/config/config.go`
- Test: `internal/config/config_test.go`
- Modify: `.env.example`
- Modify: `internal/doctor/doctor.go`
- Test: `internal/doctor/doctor_test.go`
- Modify: `README.md`
- Test: 全量验证（本任务执行）

**Interfaces:**
- Consumes: Task 3–9 全部组件。
- Produces: 可运行的 M2 平台；`WORKER_CONCURRENCY`、`GAMEBOX_CONCURRENCY` 配置项；启动时 Docker ping、对账、worker；doctor 真实 Docker 检查；README M2 文档。

- [ ] **Step 1: 让生产镜像能执行 Checker 并访问 docker.sock**

M0 的生产镜像是 `distroless/static`，没有 shell、`python3` 或 `bash`，无法执行规格中的示例 Checker；同时它以 `nonroot` 运行，默认读不到 `root:docker 0660` 的 `/var/run/docker.sock`。M2 必须同时解决这两点。

把 `Dockerfile` 的最终 stage 替换为：

```dockerfile
FROM alpine:3.22
RUN apk add --no-cache ca-certificates python3 bash \
    && addgroup -S -g 10001 shrike \
    && adduser -S -u 10001 -G shrike shrike \
    && mkdir -p /data/uploads \
    && chown -R shrike:shrike /data
COPY --from=build /out/platform /platform
EXPOSE 8080
USER shrike
ENTRYPOINT ["/platform"]
```

`deploy/docker-compose.yml` 的 `platform` 服务增加：

```yaml
    group_add:
      - "${DOCKER_GID:-999}"
```

`deploy/.env.example` 增加：

```
# 宿主机 docker.sock 的组 ID；用 `stat -c '%g' /var/run/docker.sock` 获取。
DOCKER_GID=999
```

README 的“生产部署”在 `docker compose up` 前增加：

```bash
export DOCKER_GID=$(stat -c '%g' /var/run/docker.sock)
```

并在 M2 章节说明：

- 平台运行镜像自带 `/bin/sh`、`bash`、`python3` 与 CA 证书；Checker 脚本可使用这些解释器，也可放置静态二进制。
- 平台进程以 UID 10001 运行，通过 `group_add` 加入宿主机 docker 组；`DOCKER_GID` 必须与 `stat -c '%g' /var/run/docker.sock` 一致。
- 若不想授予 docker 组，可改用 rootless Docker 或 socket proxy；v1 文档只覆盖 `group_add` 方案。

验证：

```bash
docker build -t shrike:m2 .
docker run --rm --entrypoint /bin/sh shrike:m2 -c 'command -v python3 && command -v bash'
```

Expected: 镜像构建成功；输出 `python3` 与 `bash` 的路径。

- [ ] **Step 2: 加配置项与测试**

`internal/config/config.go` 的 `Config` 增加：

```go
	WorkerConcurrency  int
	GameboxConcurrency int
```

`Load` 中追加：

```go
	c.WorkerConcurrency, err = intEnv("WORKER_CONCURRENCY", 4)
	if err != nil {
		errs = append(errs, err)
	}
	c.GameboxConcurrency, err = intEnv("GAMEBOX_CONCURRENCY", 4)
	if err != nil {
		errs = append(errs, err)
	}
	if c.WorkerConcurrency < 1 || c.WorkerConcurrency > 32 {
		errs = append(errs, fmt.Errorf("WORKER_CONCURRENCY must be between 1 and 32"))
	}
	if c.GameboxConcurrency < 1 || c.GameboxConcurrency > 32 {
		errs = append(errs, fmt.Errorf("GAMEBOX_CONCURRENCY must be between 1 and 32"))
	}
```

`internal/config/config_test.go` 追加：

```go
func TestLoadWorkerConcurrency(t *testing.T) {
	setEnv(t, validEnv())
	c, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if c.WorkerConcurrency != 4 || c.GameboxConcurrency != 4 {
		t.Fatalf("defaults = %d/%d, want 4/4", c.WorkerConcurrency, c.GameboxConcurrency)
	}
	t.Setenv("WORKER_CONCURRENCY", "0")
	if _, err := Load(); err == nil {
		t.Fatalf("WORKER_CONCURRENCY=0 should fail")
	}
	t.Setenv("WORKER_CONCURRENCY", "4")
	t.Setenv("GAMEBOX_CONCURRENCY", "33")
	if _, err := Load(); err == nil {
		t.Fatalf("GAMEBOX_CONCURRENCY=33 should fail")
	}
}
```

`.env.example` 追加：

```
# 后台任务并发与单事件容器创建并发；默认均为 4。
WORKER_CONCURRENCY=4
GAMEBOX_CONCURRENCY=4
```

`deploy/docker-compose.yml` 的 `platform.environment` 追加：

```yaml
      WORKER_CONCURRENCY: ${WORKER_CONCURRENCY:-4}
      GAMEBOX_CONCURRENCY: ${GAMEBOX_CONCURRENCY:-4}
```

- [ ] **Step 3: doctor 改为真实 Docker 检查**

`internal/doctor/doctor.go` 把 `checkDockerSocket` 替换为 `checkDocker(ctx)`：

```go
func checkDocker(ctx context.Context) error {
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return err
	}
	defer cli.Close()
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := cli.Ping(pingCtx); err != nil {
		return err
	}
	version, err := cli.ServerVersion(pingCtx)
	if err != nil {
		return err
	}
	major, _, _ := strings.Cut(version.Version, ".")
	n, err := strconv.Atoi(major)
	if err != nil {
		return fmt.Errorf("无法解析 Docker 版本 %q", version.Version)
	}
	if n < 24 {
		return fmt.Errorf("Docker %s 版本过低，需要 24+", version.Version)
	}
	return nil
}
```

`Checks` 中改为：

```go
		{Name: "docker", Err: checkDocker(ctx)},
		{Name: "port pool", Err: checkPortPool(ctx, cfg)},
```

并追加：

```go
func checkPortPool(ctx context.Context, cfg config.Config) error {
	pool, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	var used int64
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM port_allocations WHERE port BETWEEN $1 AND $2`,
		cfg.PortRangeStart, cfg.PortRangeEnd).Scan(&used); err != nil {
		return err
	}
	total := int64(cfg.PortRangeEnd - cfg.PortRangeStart + 1)
	if used >= total {
		return fmt.Errorf("端口池 %d-%d 已耗尽", cfg.PortRangeStart, cfg.PortRangeEnd)
	}
	return nil
}
```

`doctor.go` 已有 `store` import，不需要新增 gamebox import。

`doctor.go` 移除旧的 `checkDockerSocket`，补 import `strings`、`strconv`、`time`、Docker SDK。

`internal/doctor/doctor_test.go` 追加：

```go
func TestCheckDockerFailsForMissingSocket(t *testing.T) {
	t.Setenv("DOCKER_HOST", "unix:///nonexistent/shrike-doctor.sock")
	if err := checkDocker(context.Background()); err == nil {
		t.Fatalf("missing docker socket should fail")
	}
}
```

- [ ] **Step 4: main 装配 worker、预检探针与启动对账**

`cmd/server/main.go` 在创建 `queries` 之后、构造 handler 之前：

```go
	appCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	runtime, err := gamebox.NewDockerRuntime()
	if err != nil {
		logger.Error("docker client failed", "error", err)
		os.Exit(1)
	}
	defer runtime.Close()
	pingCtx, cancelPing := context.WithTimeout(context.Background(), 5*time.Second)
	if err := runtime.Ping(pingCtx); err != nil {
		cancelPing()
		logger.Error("docker engine unavailable; mount /var/run/docker.sock and retry", "error", err)
		os.Exit(1)
	}
	cancelPing()

	gameboxService := gamebox.NewService(gamebox.ServiceConfig{
		Pool:        pool,
		Logger:      logger,
		Runtime:     runtime,
		Ports:       gamebox.PortPool{Start: int32(cfg.PortRangeStart), End: int32(cfg.PortRangeEnd)},
		Concurrency: cfg.GameboxConcurrency,
	})
```

`Deps` 增加 `Gameboxes: gameboxService`；`Preflight` 增加：

```go
		Probe: preflight.DockerProbe{
			Runtime:      runtime,
			Host:         cfg.PublicHost,
			CheckerDir:   cfg.CheckerDir,
			CheckTimeout: 10 * time.Second,
			PullTimeout:  5 * time.Minute,
		},
```

HTTP server 启动后，先对账再启动 worker：

```go
	if report, err := gameboxService.ReconcileAll(appCtx); err != nil {
		logger.Error("startup reconcile failed", "error", err)
	} else {
		logger.Info("startup reconcile complete",
			"checked", report.Checked, "running", report.Running, "stopped", report.Stopped,
			"missing", report.Missing, "errors", report.Errors, "orphans", len(report.Orphans))
	}

	jobWorker := worker.New(worker.Config{
		Pool: pool, Logger: logger,
		Concurrency: cfg.WorkerConcurrency,
		PollInterval: time.Second,
		Lease:        time.Minute,
		Handlers: map[string]worker.Handler{
			gamebox.JobKindProvision: gameboxService.HandleProvisionJob,
			gamebox.JobKindStop:      gameboxService.HandleTeardownJob,
			gamebox.JobKindTeardown:  gameboxService.HandleTeardownJob,
		},
	})
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		jobWorker.Run(appCtx)
	}()
```

替换原来的：

```go
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
```

替换为：

```go
	<-appCtx.Done()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
	}
	select {
	case <-workerDone:
	case <-shutdownCtx.Done():
		logger.Warn("worker shutdown timed out; in-flight jobs will be requeued after restart")
	}
```

原文件末尾已有的 `shutdownCtx` 构造与 `srv.Shutdown` 合并到上面的代码中，不要保留两份。

`main.go` 需要新增 `gamebox`、`worker` import；删除不再使用的局部变量。

- [ ] **Step 5: 更新 README**

在 README 的“M1 赛事后端”之后新增或替换为以下 M2 章节（保留 M1 内容，标题改为“M1/M2 赛事后端”）：

````markdown
## M2 靶机编排

M2 在 M1 的配置闭环上打通容器生命周期：平台按“已批准队伍 × 已启用靶机”创建 GameBox，事务性分配端口，支持单实例重置、事件级对账与归档回收。

### 功能

- **批量拉起**：`POST /api/admin/events/{id}/gameboxes/provision` 入队 `gamebox.provision`，立即返回 `202 {"job_id":...}`；worker 按 `GAMEBOX_CONCURRENCY` 并发创建缺失实例，已有运行实例跳过，失败实例标记 `error` 并可在下次重试。已 `stopped`/`removed` 的实例不会被自动复活，需用 reset 显式重建。
- **实例查询**：`GET /api/admin/events/{id}/gameboxes` 返回队伍、靶机、内部端口、宿主端口、容器 ID、状态与错误；不返回 Flag 字段。
- **单实例重置**：`POST /api/admin/gameboxes/{id}/reset` 删除旧容器并用同一端口重建；端口被外部进程占用时重新分配并返回 `port_changed:true`。并发 reset 只有一个成功，另一个返回 409 `gamebox_busy`。
- **对账**：`POST /api/admin/events/{id}/gameboxes/reconcile` 核对容器状态与端口；平台启动时也会对 `ready/running/paused/finished` 赛事自动对账。缺失容器标记 `error`，退出的容器标记 `stopped`，孤儿容器只报告不自动删除。
- **生命周期副作用**：`start` 入队 provision；`finish` 按 `teardown_delay_seconds` 入队延迟停止；`archive` 取消未执行的 gamebox 任务并立即回收容器、端口和事件网络。
- **Docker 预检**：预检在配置校验之外，为每个启用靶机拉取/检查镜像、创建临时容器、写入或注入 Flag、执行 Checker，然后销毁临时容器。失败信息会带上镜像、容器或 Checker 的具体原因与容器日志尾部。
- **持久任务**：`jobs` 表保存任务，进程重启后继续；启动时把锁定超过 5 分钟的 running 任务重新入队。
- **Checker 执行器**：脚本 Checker 在独立进程组中运行，超时杀整个进程组；退出码 `0/1/2/3` 映射 `ok/mumble/down/error`；内置 HTTP Checker 校验状态码与正文。环境变量仅暴露白名单中的 `AWD_*`。

### 新增配置

- `WORKER_CONCURRENCY`（默认 4，1–32）：worker goroutine 数。
- `GAMEBOX_CONCURRENCY`（默认 4，1–32）：单次 provision 内并发创建容器数。
- Docker Engine 24+，平台容器必须挂载 `/var/run/docker.sock`；启动时 `Ping` 失败会直接退出。

### API 示例

```bash
BASE=http://localhost:8080
COOKIE='shrike_session=<...>'
CSRF='<...>'

# 入队批量拉起（事件需 ready/running/paused）
curl -s -X POST "$BASE/api/admin/events/1/gameboxes/provision" \
  -H "X-CSRF-Token: $CSRF" -b "$COOKIE"

# 查看实例
curl -s "$BASE/api/admin/events/1/gameboxes" -b "$COOKIE"

# 重置一个实例
curl -s -X POST "$BASE/api/admin/gameboxes/12/reset" \
  -H "X-CSRF-Token: $CSRF" -b "$COOKIE"

# 对账
curl -s -X POST "$BASE/api/admin/events/1/gameboxes/reconcile" \
  -H "X-CSRF-Token: $CSRF" -b "$COOKIE"
```

### 容器与端口

- 每场赛事一个 bridge 网络 `awd-evt-<event_id>`；容器名 `awd-evt-<event>-t<team>-tg<target>`。
- 容器非特权、`CapDrop: ALL`、`no-new-privileges`、`RestartPolicy: no`。
- 端口从 `PORT_RANGE_START..PORT_RANGE_END` 事务性分配；重置优先复用原端口。
- 归档后容器、端口分配与事件网络全部释放；未回收实例时删除赛事返回 409 `gameboxes_exist`。

### M2 边界

M2 尚无回合、Flag 轮换、提交校验、计分与实时榜单；`gameboxes.current_flag_*` 字段留给 M3。管理端尚未提供实例矩阵 UI，当前通过 API 操作。

### Docker 集成测试

```bash
TEST_DOCKER=1 TEST_DOCKER_IMAGE=busybox:1.36 \
  go test ./internal/gamebox -run TestDockerLifecycle -v
```

未设置 `TEST_DOCKER` 时该测试 SKIP；CI 不要求 Docker-in-Docker。
````

同时把 README 中“关于 docker.sock（安全边界）”的“M1 尚未调用”改为：

```markdown
平台容器挂载了宿主机的 `/var/run/docker.sock`，M2 起真正用它创建/删除靶机容器。这等价于宿主机 root 权限：能借助平台容器执行任意操作的人即可接管宿主机。
```

并把 M1 的“已知边界”段落替换为：

```markdown
### M1 边界

M1 只做配置与校验：不创建靶机容器、不生成 Flag、不产生回合、不执行 Checker。容器编排、Checker 执行、端口池、对账与重置由 M2（见上文“M2 靶机编排”）提供；回合、Flag 轮换、计分、提交与实时榜单仍待后续计划。`internal/httpapi/m1_flow_test.go` 是覆盖“建赛 → 配靶机 → 导入队伍 → 预检 → ready”的可重复验收测试。
```

## Acceptance

- [ ] `make generate` 无 diff；`sqlc` 生成的 `db.Gamebox`/`db.Job` 与迁移一致。
- [ ] `TEST_DATABASE_URL=... go test -p 1 ./... -race` 全绿。
- [ ] `TEST_DOCKER=1 ... go test ./internal/gamebox -run TestDockerLifecycle -v` 在本机 Docker 上 PASS。
- [ ] `go vet ./...`、`golangci-lint run`、`go build ./...` 全绿。
- [ ] `docker build -t shrike:m2 .` 成功；镜像内 `python3` 与 `bash` 可用；Compose 设置 `DOCKER_GID` 后 `platform doctor` 的 Docker 项通过。
- [ ] `pnpm -C web test`、`pnpm -C web build` 仍全绿（本计划不改前端）。
- [ ] 真实 Docker 手工验收：创建事件 → 配靶机 → 导入队伍 → ready → provision → 容器可访问 → reset 后容器 ID 变化、端口不变 → `docker kill` 后 reconcile 标为 stopped → archive 后容器与端口消失。
- [ ] 审计包含 `gamebox.provision_requested`、`gamebox.created`、`gamebox.reset`、`gamebox.reconciled`、`event.status_changed`。
- [ ] 未回收实例时 `revert_draft` 与 `deleteEvent` 返回 409 `gameboxes_exist`。

## Manual Acceptance

```bash
# 1. 开发数据库与平台
docker compose -f deploy/docker-compose.dev.yml up -d
cp .env.example .env
# 填入 SECRET_KEY、ADMIN_BOOTSTRAP_TOKEN、PUBLIC_HOST、DATABASE_URL
set -a && . ./.env && set +a
make api

# 2. 初始化、登录、创建赛事与靶机（沿用 M1 的 curl 流程）
# 3. 导入 2 支队伍后推进到 ready
# 4. 拉起并轮询
curl -s -X POST "$BASE/api/admin/events/1/gameboxes/provision" \
  -H "X-CSRF-Token: $CSRF" -b "$COOKIE"
curl -s "$BASE/api/admin/events/1/gameboxes" -b "$COOKIE" | jq

# 5. 验证容器
docker ps --filter label=awd.event=1
curl -s "http://$PUBLIC_HOST:<host_port>/" | head

# 6. 重置
curl -s -X POST "$BASE/api/admin/gameboxes/<id>/reset" \
  -H "X-CSRF-Token: $CSRF" -b "$COOKIE" | jq

# 7. 手工杀掉一个容器，确认不自动重启，然后对账
docker kill <container_id>
curl -s -X POST "$BASE/api/admin/events/1/gameboxes/reconcile" \
  -H "X-CSRF-Token: $CSRF" -b "$COOKIE" | jq
docker ps -a --filter label=awd.event=1

# 8. 结束并归档
curl -s -X POST "$BASE/api/admin/events/1/transition" \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF" -b "$COOKIE" \
  -d '{"action":"finish"}'
curl -s -X POST "$BASE/api/admin/events/1/transition" \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF" -b "$COOKIE" \
  -d '{"action":"archive"}'
# worker 处理完后
docker ps -a --filter label=awd.event=1     # 应为空
psql "$DATABASE_URL" -c 'SELECT count(*) FROM port_allocations WHERE event_id=1;'  # 0
```

## Spec Coverage（本计划）

| Spec 章节 | 覆盖 |
|---|---|
| 4 生命周期 | start 入队 provision、finish 延迟停止、archive 回收；revert/delete 的实例守卫 |
| 4.1 开赛向导 | 靶机容器实际拉起（预检与一键开赛的容器部分） |
| 5 总体架构 | 单进程、PostgreSQL jobs、worker、Docker Engine API |
| 6 模块接口 | `Orchestrator`/`Runtime`、`Checker`、`runner`、`worker` |
| 7 数据模型 | `gameboxes`、`port_allocations`、`jobs` 及查询 |
| 8.1 靶机与容器 | 网络、label、资源限制、安全项、端口池、不自动重启、启动对账、归档回收 |
| 9.1 脚本 Checker | exec 参数、环境白名单、退出码、超时、输出截断、进程组隔离 |
| 9.2 内置 HTTP Checker | URL 占位符、方法、状态码、正文、TLS 跳过、超时 |
| 9.3 预检 | 镜像、临时容器、Flag 注入、check/put、销毁 |
| 10 API | gameboxes 列表/provision/reconcile/reset；生命周期副作用 |
| 12 安全 | 事件级 RBAC、容器安全项、审计、Checker 环境隔离 |
| 14 测试 | 端口池并发、fake 编排、Docker 集成、worker 重试、API 流程、手工验收 |

## Known Boundaries

- 本计划不实现回合引擎、Flag 生成/轮换、提交、计分、排行榜与 WebSocket；这些属于 Plan 3/4。Checker 的每靶机/全局并发限流器已提供并测试，但 M2 的预检是串行执行，M3 回合调度才接入限流。
- 本计划不新增管理端 UI；`/admin/events/{id}` 的实例面板由后续 UI 计划接入。
- 多宿主机、K8s、Checker 容器级沙箱不在 v1 范围。
- Docker 集成测试直接用 Docker SDK 创建临时容器，不引入 testcontainers-go；用 `TEST_DOCKER` 控制，CI 默认跳过。
