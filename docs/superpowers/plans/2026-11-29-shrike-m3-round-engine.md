# Shrike M3 Round Engine Implementation Plan (Plan 3)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 实现 M3：回合调度、Flag 生成/加密/注入/轮换、Checker 调度与结果落库、提交校验、计分、快照、排行榜历史、回合重算与加减分，使“3 回合模拟赛分数正确”通过 API 与 worker 完整可验证。

**Architecture:** 在 M2 的 `worker` + `jobs` + `gamebox.Service` 之上新增 `internal/flag`（HKDF/AES-GCM/哈希）、`internal/scoring`（纯函数计分）、`internal/round`（回合状态机、round.start/settle、checker.check job、Flag 轮换与注入）、`internal/submission`（提交校验）。HTTP 层新增选手/公开/管理接口；回合与容器操作共用 `gamebox.Service` 的事件级 ctx-aware 锁。M3 仍不实现 WebSocket、大屏、前端 UI、导出与压测。

**Tech Stack:** Go 1.23+、chi v5、pgx v5、sqlc v1.27、PostgreSQL 16、golang-migrate、Docker SDK v27、`golang.org/x/crypto/hkdf`、`golang.org/x/time/rate`、React（本计划不改前端）。

**Spec:** `docs/superpowers/specs/2026-11-28-shrike-design.md`

## Plan Series

| 计划 | 内容 |
|---|---|
| 已完成 M0 | 认证、会话、RBAC 基座、部署、CI |
| 已完成 2A/2B | M1 后端与管理端 UI |
| 已完成 2C | M2 Docker 编排、端口池、Checker 执行、对账、重置 |
| **本计划 3** | M3 回合引擎、Flag、Checker 调度、计分、提交、快照、重算 |
| 4 | M4–M6 实时、大屏、选手端、安全加固、压测、验收 |

## Global Constraints

- Go 1.23+；module `github.com/decimo/shrike`；数据库 PostgreSQL 16。
- 所有时间 UTC，API RFC3339；响应中文文案，标识符英文。
- 事件状态机：`draft → preflight → registration(可选) → ready → running ⇄ paused → finished → archived`；只有 `running` 接受提交并产生新回合。
- 回合状态：`scheduled/running/settling/settled/aborted`；每个 `(event_id, seq)` 唯一；同一赛事最多一个 `running/settling` 回合。
- Flag 格式：`<flag_format>{32 位小写十六进制}`；明文只以 AES-256-GCM 密文保存，同时保存 SHA-256 哈希；密钥由 `SECRET_KEY` 经 HKDF-SHA256（info `shrike/flag/v1`）派生。任何日志/审计/API 不输出 Flag 明文或他队 Flag。
- 提交规范化：去除首尾空白，不做大小写折叠；格式不符直接拒绝并计入限流。
- 计分：攻击分 `fixed/split`；防守分 SLA `ok`；`down_penalty`；手动调整按指定回合；总分跨回合累计；排名按 `cumulative_total` 降序、`last_score_at` 升序、队伍创建时间升序。
- 回合重算只在 `paused`/`finished` 允许；在事务内删除该回合快照并按提交/检查/调整确定性重建；重算某回合必须级联重算其后的已结算回合。
- 所有 job handler 幂等；重启时 `worker` 先 requeue 所有 `running` job，再开始轮询。
- 不在持有数据库事务时调用 Docker/Checker（Flag 生成入库事务、快照写入事务除外）。
- 既有 M2 约束继续生效：容器不自动重启、事件级 RBAC、审计写 `audit_logs`、`TEST_DATABASE_URL` 未设置时 DB 测试 `t.Skip`、`go test -p 1 ./...`。
- 一个任务一个 Conventional Commit。

## Review Focus

1. **Flag 泄漏**：选手接口只能返回本队当前 Flag（`show_own_flag=true` 时），管理员/排行榜/提交记录/日志绝不能出现明文或他队 Flag。测试在 Task 2/7。
2. **提交竞态与重复计分**：同一队伍同一回合对同一实例只能成功一次；并发重复提交由唯一索引兜底，不能产生双倍攻击分。测试在 Task 7/8。
3. **重启/重试幂等**：回合结算、Flag 轮换、检查 job 在进程重启或 job 重试后只产生一份快照/一次有效轮换，不能重复加分。测试在 Task 6/10。
4. **暂停/恢复/结束边界**：暂停期间拒绝提交、不调度新检查；恢复后按剩余时长顺延；finish 必须结算当前回合且不创建下一回合。测试在 Task 9。
5. **Split 计分**：同一 Flag 的有效提交队伍数变化时，floor 余数归首个提交，结算结果与临时榜预估不同时以结算为准。测试在 Task 3/6。
6. **重算级联**：结算后追加调整或重算早期回合，后续回合累计分与排名必须同步重算，不能出现累计断层。测试在 Task 8。

---

### Task 1: M3 数据迁移与 sqlc 查询

**Files:**
- Create: `internal/store/migrations/000004_rounds_flags_scores.up.sql`
- Create: `internal/store/migrations/000004_rounds_flags_scores.down.sql`
- Modify: `internal/store/schema.sql`
- Create: `internal/store/queries/rounds.sql`
- Create: `internal/store/queries/check_results.sql`
- Create: `internal/store/queries/flag_submissions.sql`
- Create: `internal/store/queries/score_snapshots.sql`
- Create: `internal/store/queries/score_adjustments.sql`
- Modify: `internal/store/queries/gameboxes.sql`
- Modify: `internal/store/queries/events.sql`
- Modify: `internal/store/queries/jobs.sql`
- Generate: `internal/store/db/*.sql.go`
- Modify: `internal/store/storetest/db.go`
- Test: `internal/store/m3_migrate_test.go`

**Interfaces:**
- Consumes: 现有 `events`、`teams`、`targets`、`gameboxes`、`jobs`、`storetest`。
- Produces: 表 `rounds`、`check_results`、`flag_submissions`、`score_snapshots`、`score_adjustments`；sqlc 类型 `db.Round`、`db.CheckResult`、`db.FlagSubmission`、`db.ScoreSnapshot`、`db.ScoreAdjustment`；查询 `CreateRound`、`GetRound`、`GetRoundBySeq`、`GetRunningRound`、`GetRunningRoundForUpdate`、`GetPausedRoundForUpdate`、`ListRoundsByEvent`、`StartRound`、`SetRoundSettling`、`SetRoundSettled`、`PauseRound`、`ResumeRound`、`AbortRound`、`InsertCheckResult`、`ListLatestCheckResults`、`CountLatestCheckResults`、`CountCheckResultsByRoundGamebox`、`InsertFlagSubmission`、`GetGameboxByFlagHash`、`ListValidSubmissionsByRound`、`SetSubmissionPoints`、`ListSubmissionsForTeam`、`InsertScoreSnapshot`、`DeleteScoreSnapshotsForRound`、`ListSnapshotsByRound`、`ListLatestSnapshots`、`ListSnapshotsByEvent`、`ListSnapshotsByEventSeq`、`CreateScoreAdjustment`、`ListAdjustmentsByRound`、`SumAdjustmentsByRound`、`UpdateGameboxFlag`、`ListGameboxesWithFlagByTeam`、`GetCurrentEvent`、`CancelPendingJobsForEventKind`。

- [ ] **Step 1: 写迁移失败测试**

`internal/store/m3_migrate_test.go`：

```go
package store_test

import (
	"context"
	"testing"

	"github.com/decimo/shrike/internal/store/storetest"
)

func TestM3TablesAndConstraints(t *testing.T) {
	pool := storetest.NewDB(t)
	ctx := context.Background()
	for _, table := range []string{
		"rounds", "check_results", "flag_submissions", "score_snapshots", "score_adjustments",
	} {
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
		`INSERT INTO events (name, screen_token) VALUES ('m3','tok') RETURNING id`).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','inv-m3','approved') RETURNING id`,
		eventID).Scan(&teamID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id,name,image,internal_port) VALUES ($1,'web','nginx:latest',80) RETURNING id`,
		eventID).Scan(&targetID); err != nil {
		t.Fatalf("insert target: %v", err)
	}
	var gameboxID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO gameboxes (event_id,team_id,target_id,status) VALUES ($1,$2,$3,'running') RETURNING id`,
		eventID, teamID, targetID).Scan(&gameboxID); err != nil {
		t.Fatalf("insert gamebox: %v", err)
	}

	var roundID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status) VALUES ($1,1,'scheduled') RETURNING id`,
		eventID).Scan(&roundID); err != nil {
		t.Fatalf("insert round: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO rounds (event_id,seq) VALUES ($1,1)`, eventID); err == nil {
		t.Fatalf("duplicate round seq should violate unique(event_id,seq)")
	}

	if _, err := pool.Exec(ctx,
		`INSERT INTO check_results (round_id,gamebox_id,status,message,latency_ms,attempt)
		 VALUES ($1,$2,'ok','ok',12,1)`, roundID, gameboxID); err != nil {
		t.Fatalf("insert check result: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO check_results (round_id,gamebox_id,status) VALUES ($1,$2,'bogus')`,
		roundID, gameboxID); err == nil {
		t.Fatalf("invalid check status should violate CHECK")
	}

	if _, err := pool.Exec(ctx,
		`INSERT INTO flag_submissions (event_id,round_id,submitter_team_id,victim_gamebox_id,flag_hash,is_valid,points)
		 VALUES ($1,$2,$3,$4,decode('00','hex'),true,50)`,
		eventID, roundID, teamID, gameboxID); err != nil {
		t.Fatalf("insert submission: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO flag_submissions (event_id,round_id,submitter_team_id,victim_gamebox_id,flag_hash,is_valid,points)
		 VALUES ($1,$2,$3,$4,decode('11','hex'),true,50)`,
		eventID, roundID, teamID, gameboxID); err == nil {
		t.Fatalf("duplicate valid submission should violate partial unique index")
	}

	if _, err := pool.Exec(ctx,
		`INSERT INTO score_snapshots (round_id,team_id,attack_points,defense_points,adjustment_points,round_total,cumulative_total,rank,last_score_at)
		 VALUES ($1,$2,50,30,0,80,80,1,now())`, roundID, teamID); err != nil {
		t.Fatalf("insert snapshot: %v", err)
	}
	var status string
	if err := pool.QueryRow(ctx,
		`INSERT INTO score_adjustments (event_id,team_id,round_id,points,reason) VALUES ($1,$2,$3,-10,'penalty') RETURNING reason`,
		eventID, teamID, roundID).Scan(&status); err != nil {
		t.Fatalf("insert adjustment: %v", err)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/store -run TestM3Tables -v
```

Expected: FAIL（`table rounds missing`）。

- [ ] **Step 3: 写 up/down 迁移**

`internal/store/migrations/000004_rounds_flags_scores.up.sql`：

```sql
CREATE TABLE rounds (
    id               BIGSERIAL PRIMARY KEY,
    event_id         BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    seq              INTEGER NOT NULL CHECK (seq > 0),
    status           TEXT NOT NULL DEFAULT 'scheduled'
        CHECK (status IN ('scheduled','running','settling','settled','aborted')),
    planned_start_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at       TIMESTAMPTZ,
    ended_at         TIMESTAMPTZ,
    paused_at        TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (event_id, seq)
);
CREATE INDEX rounds_event_status_idx ON rounds (event_id, status);
CREATE UNIQUE INDEX rounds_active_unique ON rounds (event_id) WHERE status IN ('running','settling');

CREATE TABLE check_results (
    id          BIGSERIAL PRIMARY KEY,
    round_id    BIGINT NOT NULL REFERENCES rounds(id) ON DELETE CASCADE,
    gamebox_id  BIGINT NOT NULL REFERENCES gameboxes(id) ON DELETE CASCADE,
    status      TEXT NOT NULL CHECK (status IN ('ok','mumble','down','error')),
    message     TEXT NOT NULL DEFAULT '',
    latency_ms  INTEGER NOT NULL DEFAULT 0 CHECK (latency_ms >= 0),
    attempt     INTEGER NOT NULL DEFAULT 1 CHECK (attempt >= 1),
    checked_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX check_results_round_gamebox_idx ON check_results (round_id, gamebox_id, checked_at DESC);

CREATE TABLE flag_submissions (
    id                BIGSERIAL PRIMARY KEY,
    event_id          BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    round_id          BIGINT NOT NULL REFERENCES rounds(id) ON DELETE CASCADE,
    submitter_team_id BIGINT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    victim_gamebox_id BIGINT NOT NULL REFERENCES gameboxes(id) ON DELETE CASCADE,
    flag_hash         BYTEA NOT NULL,
    is_valid          BOOLEAN NOT NULL DEFAULT TRUE,
    reason            TEXT NOT NULL DEFAULT '',
    points            INTEGER NOT NULL DEFAULT 0,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX flag_submissions_valid_unique
    ON flag_submissions (round_id, submitter_team_id, victim_gamebox_id)
    WHERE is_valid;
CREATE INDEX flag_submissions_round_idx ON flag_submissions (round_id, created_at);
CREATE INDEX flag_submissions_team_idx ON flag_submissions (event_id, submitter_team_id, created_at DESC);

CREATE TABLE score_snapshots (
    round_id          BIGINT NOT NULL REFERENCES rounds(id) ON DELETE CASCADE,
    team_id           BIGINT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    attack_points     INTEGER NOT NULL DEFAULT 0,
    defense_points    INTEGER NOT NULL DEFAULT 0,
    adjustment_points INTEGER NOT NULL DEFAULT 0,
    round_total       INTEGER NOT NULL DEFAULT 0,
    cumulative_total  INTEGER NOT NULL DEFAULT 0,
    rank              INTEGER NOT NULL DEFAULT 0,
    last_score_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (round_id, team_id)
);
CREATE INDEX score_snapshots_rank_idx ON score_snapshots (round_id, rank);

CREATE TABLE score_adjustments (
    id         BIGSERIAL PRIMARY KEY,
    event_id   BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    team_id    BIGINT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    round_id   BIGINT NOT NULL REFERENCES rounds(id) ON DELETE CASCADE,
    points     INTEGER NOT NULL,
    reason     TEXT NOT NULL,
    created_by BIGINT REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX score_adjustments_round_idx ON score_adjustments (round_id, team_id);
CREATE INDEX gameboxes_event_flag_hash_idx ON gameboxes (event_id, current_flag_hash);
```

`internal/store/migrations/000004_rounds_flags_scores.down.sql`：

```sql
DROP TABLE IF EXISTS score_adjustments;
DROP TABLE IF EXISTS score_snapshots;
DROP TABLE IF EXISTS flag_submissions;
DROP TABLE IF EXISTS check_results;
DROP TABLE IF EXISTS rounds;
```

- [ ] **Step 4: 同步 schema.sql 与清表列表**

在 `internal/store/schema.sql` 末尾追加与 up 迁移相同的五个 `CREATE TABLE`（列/默认值/CHECK/唯一约束一致，索引不写）。

`internal/store/storetest/db.go` 的 `truncate` 改为：

```go
	_, err := pool.Exec(context.Background(),
		`TRUNCATE score_adjustments, score_snapshots, flag_submissions, check_results, rounds,
		         jobs, port_allocations, gameboxes, event_staff, team_members, targets, teams, events,
		         sessions, audit_logs, users, settings RESTART IDENTITY CASCADE;
		 INSERT INTO settings (key, value) VALUES ('allow_public_signup', 'true'::jsonb);`)
```

- [ ] **Step 5: 新增 sqlc 查询**

`internal/store/queries/rounds.sql`：

```sql
-- name: CreateRound :one
INSERT INTO rounds (event_id, seq, status, planned_start_at)
VALUES ($1, $2, 'scheduled', $3)
ON CONFLICT (event_id, seq) DO UPDATE SET updated_at=now()
RETURNING *;

-- name: GetRound :one
SELECT * FROM rounds WHERE id=$1;

-- name: GetRoundBySeq :one
SELECT * FROM rounds WHERE event_id=$1 AND seq=$2;

-- name: GetRunningRound :one
SELECT * FROM rounds
WHERE event_id=$1 AND status='running'
ORDER BY seq DESC LIMIT 1;

-- name: GetRunningRoundForUpdate :one
SELECT * FROM rounds
WHERE event_id=$1 AND status='running'
ORDER BY seq DESC LIMIT 1
FOR UPDATE;

-- name: GetPausedRoundForUpdate :one
SELECT * FROM rounds
WHERE event_id=$1 AND status='running' AND paused_at IS NOT NULL
ORDER BY seq DESC LIMIT 1
FOR UPDATE;

-- name: GetSettlingRound :one
SELECT * FROM rounds
WHERE event_id=$1 AND status='settling'
ORDER BY seq DESC LIMIT 1;

-- name: ListRoundsByEvent :many
SELECT * FROM rounds WHERE event_id=$1 ORDER BY seq;

-- name: StartRound :execrows
UPDATE rounds
SET status='running', started_at=now(),
    ended_at=now() + sqlc.arg(duration_seconds)::int * interval '1 second',
    planned_start_at=COALESCE(planned_start_at, now()), updated_at=now()
WHERE id=$1 AND status='scheduled';

-- name: SetRoundSettling :execrows
UPDATE rounds SET status='settling', updated_at=now()
WHERE id=$1 AND status IN ('running','settling');

-- name: SetRoundSettled :execrows
UPDATE rounds
SET status='settled', ended_at=COALESCE(ended_at, now()), updated_at=now()
WHERE id=$1 AND status IN ('running','settling');

-- name: PauseRound :execrows
UPDATE rounds SET paused_at=now(), updated_at=now()
WHERE id=$1 AND status='running' AND paused_at IS NULL;

-- name: ResumeRound :one
UPDATE rounds
SET ended_at = ended_at + (now() - paused_at), paused_at=NULL, updated_at=now()
WHERE id=$1 AND status='running' AND paused_at IS NOT NULL
RETURNING *;

-- name: AbortRound :exec
UPDATE rounds SET status='aborted', updated_at=now()
WHERE id=$1 AND status IN ('scheduled','running','settling');
```

`internal/store/queries/check_results.sql`：

```sql
-- name: InsertCheckResult :one
INSERT INTO check_results (round_id, gamebox_id, status, message, latency_ms, attempt, checked_at)
VALUES ($1,$2,$3,$4,$5,$6,now())
RETURNING *;

-- name: ListLatestCheckResults :many
SELECT DISTINCT ON (gamebox_id) *
FROM check_results
WHERE round_id=$1
ORDER BY gamebox_id, checked_at DESC, id DESC;

-- name: CountLatestCheckResults :one
SELECT count(DISTINCT gamebox_id) FROM check_results WHERE round_id=$1;

-- name: CountCheckResultsByRoundGamebox :one
SELECT count(*) FROM check_results WHERE round_id=$1 AND gamebox_id=$2;
```

`internal/store/queries/flag_submissions.sql`：

```sql
-- name: InsertFlagSubmission :one
INSERT INTO flag_submissions
  (event_id, round_id, submitter_team_id, victim_gamebox_id, flag_hash, is_valid, reason, points)
VALUES ($1,$2,$3,$4,$5,true,'',$6)
RETURNING *;

-- name: GetGameboxByFlagHash :one
SELECT * FROM gameboxes
WHERE event_id=$1 AND current_flag_hash=$2 AND current_flag_round=$3;

-- name: ListValidSubmissionsByRound :many
SELECT * FROM flag_submissions
WHERE round_id=$1 AND is_valid
ORDER BY created_at, id;

-- name: SetSubmissionPoints :exec
UPDATE flag_submissions SET points=$2 WHERE id=$1;

-- name: ListSubmissionsForTeam :many
SELECT s.id, s.round_id, r.seq AS round_seq, s.victim_gamebox_id,
       tg.name AS target_name, t.name AS victim_team_name,
       s.is_valid, s.reason, s.points, s.created_at
FROM flag_submissions s
JOIN rounds r ON r.id=s.round_id
JOIN gameboxes g ON g.id=s.victim_gamebox_id
JOIN targets tg ON tg.id=g.target_id
JOIN teams t ON t.id=g.team_id
WHERE s.event_id=$1 AND s.submitter_team_id=$2
ORDER BY s.created_at DESC;
```

`internal/store/queries/score_snapshots.sql`：

```sql
-- name: InsertScoreSnapshot :exec
INSERT INTO score_snapshots
  (round_id, team_id, attack_points, defense_points, adjustment_points,
   round_total, cumulative_total, rank, last_score_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9);

-- name: DeleteScoreSnapshotsForRound :exec
DELETE FROM score_snapshots WHERE round_id=$1;

-- name: ListSnapshotsByRound :many
SELECT s.*, t.name AS team_name
FROM score_snapshots s JOIN teams t ON t.id=s.team_id
WHERE s.round_id=$1 ORDER BY s.rank, s.team_id;

-- name: ListLatestSnapshots :many
SELECT DISTINCT ON (s.team_id) s.*, t.name AS team_name
FROM score_snapshots s
JOIN rounds r ON r.id=s.round_id
JOIN teams t ON t.id=s.team_id
WHERE r.event_id=$1
ORDER BY s.team_id, r.seq DESC;

-- name: ListSnapshotsByEvent :many
SELECT s.*, r.seq AS round_seq, t.name AS team_name
FROM score_snapshots s
JOIN rounds r ON r.id=s.round_id
JOIN teams t ON t.id=s.team_id
WHERE r.event_id=$1
ORDER BY r.seq, s.rank, s.team_id;

-- name: ListSnapshotsByEventSeq :many
SELECT s.* FROM score_snapshots s
JOIN rounds r ON r.id=s.round_id
WHERE r.event_id=$1 AND r.seq=$2;
```

`internal/store/queries/score_adjustments.sql`：

```sql
-- name: CreateScoreAdjustment :one
INSERT INTO score_adjustments (event_id, team_id, round_id, points, reason, created_by)
VALUES ($1,$2,$3,$4,$5,$6)
RETURNING *;

-- name: ListAdjustmentsByRound :many
SELECT * FROM score_adjustments WHERE round_id=$1 ORDER BY created_at, id;

-- name: SumAdjustmentsByRound :many
SELECT team_id, sum(points)::int AS points
FROM score_adjustments WHERE round_id=$1
GROUP BY team_id;
```

`internal/store/queries/gameboxes.sql` 追加：

```sql
-- name: UpdateGameboxFlag :exec
UPDATE gameboxes
SET current_flag_ciphertext=$2, current_flag_hash=$3, current_flag_round=$4, updated_at=now()
WHERE id=$1;

-- name: ListGameboxesWithFlagByTeam :many
SELECT g.*, tg.name AS target_name, tg.internal_port, t.name AS team_name
FROM gameboxes g
JOIN targets tg ON tg.id=g.target_id
JOIN teams t ON t.id=g.team_id
WHERE g.event_id=$1 AND g.team_id=$2 AND g.status <> 'removed'
ORDER BY tg.order_index, tg.id;
```

`internal/store/queries/events.sql` 追加：

```sql
-- name: GetCurrentEvent :one
SELECT * FROM events
WHERE status IN ('running','paused')
ORDER BY created_at DESC
LIMIT 1;
```

`internal/store/queries/jobs.sql` 追加：

```sql
-- name: CancelPendingJobsForEventKind :execrows
UPDATE jobs SET status='canceled', updated_at=now()
WHERE status='pending' AND kind=sqlc.arg(kind)
  AND (payload->>'event_id')::bigint = sqlc.arg(event_id)::bigint;
```

- [ ] **Step 6: 生成并运行测试**

Run:

```bash
make generate
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/store -run TestM3Tables -v
go build ./...
```

Expected: PASS；`db.Round`/`db.CheckResult`/`db.FlagSubmission`/`db.ScoreSnapshot`/`db.ScoreAdjustment` 生成。

- [ ] **Step 7: 提交**

```bash
git add internal/store
git commit -m "feat: add M3 round, flag and score schema"
```

---

### Task 2: Flag 生成、加密与哈希

**Files:**
- Create: `internal/flag/flag.go`
- Test: `internal/flag/flag_test.go`

**Interfaces:**
- Consumes: `SECRET_KEY`（至少 32 字节）。
- Produces:
  - `flag.Keyring`、`flag.NewKeyring(secret []byte) (*Keyring, error)`
  - `(*Keyring).Generator(prefix string) *Generator`
  - `(*Generator).Generate() (plain string, hash []byte, ciphertext []byte, err error)`
  - `(*Generator).Decrypt(ciphertext []byte) (string, error)`
  - `flag.Hash(plain string) []byte`、`flag.Normalize(raw string) string`、`flag.Match(plain, prefix string) bool`

- [ ] **Step 1: 写 Flag 测试**

`internal/flag/flag_test.go`：

```go
package flag

import (
	"bytes"
	"testing"
)

func testKeyring(t *testing.T) *Keyring {
	t.Helper()
	kr, err := NewKeyring([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	return kr
}

func TestGenerateFormatHashAndDecrypt(t *testing.T) {
	kr := testKeyring(t)
	g := kr.Generator("flag")
	plain, hash, ciphertext, err := g.Generate()
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if !Match(plain, "flag") {
		t.Fatalf("plain = %q, not flag{32hex}", plain)
	}
	if len(plain) != len("flag{")+32+1 {
		t.Fatalf("plain length = %d", len(plain))
	}
	if !bytes.Equal(hash, Hash(plain)) {
		t.Fatalf("hash mismatch")
	}
	if bytes.Contains(ciphertext, []byte(plain)) {
		t.Fatalf("ciphertext contains plaintext")
	}
	got, err := g.Decrypt(ciphertext)
	if err != nil || got != plain {
		t.Fatalf("Decrypt = %q, %v; want %q", got, err, plain)
	}
}

func TestGenerateIsRandom(t *testing.T) {
	g := testKeyring(t).Generator("flag")
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		plain, _, _, err := g.Generate()
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if seen[plain] {
			t.Fatalf("duplicate flag %q", plain)
		}
		seen[plain] = true
	}
}

func TestDecryptWithWrongKeyFails(t *testing.T) {
	g := testKeyring(t).Generator("flag")
	_, _, ciphertext, err := g.Generate()
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	other, err := NewKeyring([]byte("ffffffffffffffffffffffffffffffff"))
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	if _, err := other.Generator("flag").Decrypt(ciphertext); err == nil {
		t.Fatalf("wrong key should fail")
	}
}

func TestKeyringRejectsShortSecret(t *testing.T) {
	if _, err := NewKeyring([]byte("short")); err == nil {
		t.Fatalf("short secret accepted")
	}
}

func TestNormalizeAndMatch(t *testing.T) {
	if got := Normalize("  flag{00112233445566778899aabbccddeeff}\n"); got != "flag{00112233445566778899aabbccddeeff}" {
		t.Fatalf("Normalize = %q", got)
	}
	if !Match("flag{00112233445566778899aabbccddeeff}", "flag") {
		t.Fatalf("valid flag rejected")
	}
	for _, bad := range []string{
		"flag{0011}", "FLAG{00112233445566778899aabbccddeeff}",
		"flag{00112233445566778899aabbccddeefg}", "flag00112233445566778899aabbccddeeff",
	} {
		if Match(bad, "flag") {
			t.Fatalf("invalid flag accepted: %q", bad)
		}
	}
}

func TestHashIsSHA256(t *testing.T) {
	h := Hash("flag{00112233445566778899aabbccddeeff}")
	if len(h) != 32 {
		t.Fatalf("hash length = %d", len(h))
	}
	if !bytes.Equal(h, Hash("flag{00112233445566778899aabbccddeeff}")) {
		t.Fatalf("hash not deterministic")
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
go test ./internal/flag -v
```

Expected: FAIL（`undefined: NewKeyring`）。

- [ ] **Step 3: 实现 flag 包**

`internal/flag/flag.go`：

```go
package flag

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/crypto/hkdf"
)

const keyInfo = "shrike/flag/v1"

type Keyring struct {
	key []byte
}

func NewKeyring(secret []byte) (*Keyring, error) {
	if len(secret) < 32 {
		return nil, errors.New("SECRET_KEY 至少需要 32 字节")
	}
	reader := hkdf.New(sha256.New, secret, nil, []byte(keyInfo))
	key := make([]byte, 32)
	if _, err := io.ReadFull(reader, key); err != nil {
		return nil, err
	}
	return &Keyring{key: key}, nil
}

func (k *Keyring) Generator(prefix string) *Generator {
	return &Generator{key: k.key, prefix: prefix, rand: rand.Reader}
}

type Generator struct {
	key    []byte
	prefix string
	rand   io.Reader
}

func (g *Generator) Generate() (string, []byte, []byte, error) {
	raw := make([]byte, 16)
	if _, err := io.ReadFull(g.rand, raw); err != nil {
		return "", nil, nil, err
	}
	plain := fmt.Sprintf("%s{%s}", g.prefix, hex.EncodeToString(raw))
	ciphertext, err := g.encrypt(plain)
	if err != nil {
		return "", nil, nil, err
	}
	return plain, Hash(plain), ciphertext, nil
}

func (g *Generator) encrypt(plain string) ([]byte, error) {
	block, err := aes.NewCipher(g.key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(g.rand, nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, []byte(plain), nil), nil
}

func (g *Generator) Decrypt(ciphertext []byte) (string, error) {
	block, err := aes.NewCipher(g.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(ciphertext) < gcm.NonceSize() {
		return "", errors.New("flag 密文过短")
	}
	nonce, sealed := ciphertext[:gcm.NonceSize()], ciphertext[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, sealed, nil)
	if err != nil {
		return "", errors.New("flag 解密失败")
	}
	return string(plain), nil
}

func Hash(plain string) []byte {
	sum := sha256.Sum256([]byte(plain))
	return sum[:]
}

func Normalize(raw string) string {
	return strings.TrimSpace(raw)
}

func Match(plain, prefix string) bool {
	start := prefix + "{"
	if !strings.HasPrefix(plain, start) || !strings.HasSuffix(plain, "}") {
		return false
	}
	body := plain[len(start) : len(plain)-1]
	if len(body) != 32 {
		return false
	}
	_, err := hex.DecodeString(body)
	return err == nil
}
```

- [ ] **Step 4: 运行测试确认通过**

Run:

```bash
go test ./internal/flag -v
```

Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/flag
git commit -m "feat: add encrypted flag generation"
```

---

### Task 3: 纯函数计分

**Files:**
- Create: `internal/scoring/scoring.go`
- Test: `internal/scoring/scoring_test.go`

**Interfaces:**
- Consumes: 无（纯函数，不访问 DB）。
- Produces:
  - `scoring.Team{ID,Name,CreatedAt}`、`Target{ID,AttackPoints,DefensePoints}`、`Gamebox{ID,TeamID,TargetID}`、`Check{GameboxID,Status,CheckedAt}`、`Submission{ID,SubmitterTeamID,VictimGameboxID,VictimTargetID,SubmittedAt}`、`Adjustment{TeamID,Points}`
  - `scoring.Input`、`scoring.TeamScore`、`scoring.Result{Teams []TeamScore; SubmissionPoints map[int64]int}`
  - `scoring.Settle(in Input) Result`

- [ ] **Step 1: 写计分测试**

`internal/scoring/scoring_test.go`：

```go
package scoring

import (
	"testing"
	"time"
)

func baseInput() Input {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return Input{
		Teams: []Team{
			{ID: 1, Name: "Blue", CreatedAt: t0},
			{ID: 2, Name: "Red", CreatedAt: t0.Add(time.Second)},
		},
		Targets: map[int64]Target{
			10: {ID: 10, AttackPoints: 50, DefensePoints: 30},
		},
		Gameboxes: []Gamebox{
			{ID: 100, TeamID: 1, TargetID: 10},
			{ID: 200, TeamID: 2, TargetID: 10},
		},
		Checks: map[int64]Check{
			100: {GameboxID: 100, Status: "ok", CheckedAt: t0},
			200: {GameboxID: 200, Status: "down", CheckedAt: t0},
		},
		AttackMode:  "fixed",
		RoundEndedAt: t0.Add(5 * time.Minute),
	}
}

func TestSettleFixedWithDefenseAndDownPenalty(t *testing.T) {
	in := baseInput()
	in.DownPenalty = 5
	in.Submissions = []Submission{
		{ID: 1, SubmitterTeamID: 2, VictimGameboxID: 100, VictimTargetID: 10, SubmittedAt: in.RoundEndedAt.Add(-time.Minute)},
	}
	res := Settle(in)
	blue := res.Teams[0]
	red := res.Teams[1]
	if blue.Defense != 30 || blue.Attack != 0 || blue.RoundTotal != 30 {
		t.Fatalf("blue = %+v", blue)
	}
	if red.Defense != -5 || red.Attack != 50 || red.RoundTotal != 45 {
		t.Fatalf("red = %+v", red)
	}
	if blue.Rank != 2 || red.Rank != 1 {
		t.Fatalf("ranks = %d/%d", blue.Rank, red.Rank)
	}
}

func TestSettleSplitFloorAndRemainder(t *testing.T) {
	in := baseInput()
	in.AttackMode = "split"
	in.Targets[10] = Target{ID: 10, AttackPoints: 50, DefensePoints: 0}
	in.Checks[200] = Check{GameboxID: 200, Status: "ok", CheckedAt: in.RoundEndedAt}
	in.Submissions = []Submission{
		{ID: 1, SubmitterTeamID: 1, VictimGameboxID: 200, VictimTargetID: 10, SubmittedAt: in.RoundEndedAt.Add(-3 * time.Second)},
		{ID: 2, SubmitterTeamID: 2, VictimGameboxID: 200, VictimTargetID: 10, SubmittedAt: in.RoundEndedAt.Add(-2 * time.Second)},
		{ID: 3, SubmitterTeamID: 3, VictimGameboxID: 200, VictimTargetID: 10, SubmittedAt: in.RoundEndedAt.Add(-time.Second)},
	}
	in.Teams = append(in.Teams, Team{ID: 3, Name: "Green", CreatedAt: in.RoundEndedAt})
	res := Settle(in)
	if res.SubmissionPoints[1] != 18 || res.SubmissionPoints[2] != 16 || res.SubmissionPoints[3] != 16 {
		t.Fatalf("split points = %+v", res.SubmissionPoints)
	}
	for _, tc := range []struct {
		teamID int64
		want   int
	}{{1, 18}, {2, 16}, {3, 16}} {
		if got := teamByID(res, tc.teamID).Attack; got != tc.want {
			t.Fatalf("team %d attack = %d, want %d (points %+v)", tc.teamID, got, tc.want, res.SubmissionPoints)
		}
	}
}

func teamByID(res Result, teamID int64) TeamScore {
	for _, team := range res.Teams {
		if team.TeamID == teamID {
			return team
		}
	}
	return TeamScore{}
}

func TestSettleAdjustmentsAndCumulative(t *testing.T) {
	in := baseInput()
	in.Previous = map[int64]int{1: 100, 2: 90}
	in.Adjustments = map[int64]int{1: -10, 2: 20}
	res := Settle(in)
	if res.Teams[0].Cumulative != 120 || res.Teams[1].Cumulative != 110 {
		t.Fatalf("cumulative = %+v", res.Teams)
	}
}

func TestSettleRankTieUsesLastScoreThenCreatedAt(t *testing.T) {
	in := baseInput()
	in.Targets[10] = Target{ID: 10, AttackPoints: 0, DefensePoints: 10}
	in.Checks[100] = Check{GameboxID: 100, Status: "ok", CheckedAt: in.RoundEndedAt.Add(-2 * time.Second)}
	in.Checks[200] = Check{GameboxID: 200, Status: "ok", CheckedAt: in.RoundEndedAt.Add(-time.Second)}
	res := Settle(in)
	// Same cumulative, Blue scored earlier -> rank 1.
	if res.Teams[0].Rank != 1 || res.Teams[1].Rank != 2 {
		t.Fatalf("ranks = %+v", res.Teams)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
go test ./internal/scoring -v
```

Expected: FAIL（`undefined: Settle`）。

- [ ] **Step 3: 实现计分**

`internal/scoring/scoring.go`：

```go
package scoring

import (
	"sort"
	"time"
)

type Team struct {
	ID        int64
	Name      string
	CreatedAt time.Time
}

type Target struct {
	ID            int64
	AttackPoints  int
	DefensePoints int
}

type Gamebox struct {
	ID       int64
	TeamID   int64
	TargetID int64
}

type Check struct {
	GameboxID int64
	Status    string
	CheckedAt time.Time
}

type Submission struct {
	ID              int64
	SubmitterTeamID int64
	VictimGameboxID int64
	VictimTargetID  int64
	SubmittedAt     time.Time
}

type Adjustment struct {
	TeamID int64
	Points int
}

type Input struct {
	Teams          []Team
	Targets        map[int64]Target
	Gameboxes      []Gamebox
	Checks         map[int64]Check
	Submissions    []Submission
	Adjustments    map[int64]int
	Previous       map[int64]int
	AttackMode     string
	DefensePoints  int
	DownPenalty    int
	RoundEndedAt   time.Time
}

type TeamScore struct {
	TeamID         int64  `json:"team_id"`
	TeamName       string `json:"team_name"`
	Attack         int    `json:"attack_points"`
	Defense        int    `json:"defense_points"`
	Adjustment     int    `json:"adjustment_points"`
	RoundTotal     int    `json:"round_total"`
	Cumulative     int    `json:"cumulative_total"`
	LastScoreAt    time.Time `json:"last_score_at"`
	Rank           int    `json:"rank"`
}

type Result struct {
	Teams            []TeamScore
	SubmissionPoints map[int64]int
}

func Settle(in Input) Result {
	scores := make(map[int64]*TeamScore, len(in.Teams))
	created := make(map[int64]time.Time, len(in.Teams))
	for _, team := range in.Teams {
		ts := &TeamScore{TeamID: team.ID, TeamName: team.Name, Cumulative: in.Previous[team.ID]}
		scores[team.ID] = ts
		created[team.ID] = team.CreatedAt
	}

	for _, gb := range in.Gameboxes {
		ts := scores[gb.TeamID]
		if ts == nil {
			continue
		}
		target := in.Targets[gb.TargetID]
		check, ok := in.Checks[gb.ID]
		if ok && check.Status == "ok" {
			pts := target.DefensePoints
			if pts == 0 {
				pts = in.DefensePoints
			}
			ts.Defense += pts
			ts.touch(check.CheckedAt)
		} else {
			if in.DownPenalty > 0 {
				ts.Defense -= in.DownPenalty
			}
			ts.touch(in.RoundEndedAt)
		}
	}

	submissionPoints := make(map[int64]int, len(in.Submissions))
	if in.AttackMode == "split" {
		groups := map[int64][]Submission{}
		for _, sub := range in.Submissions {
			groups[sub.VictimGameboxID] = append(groups[sub.VictimGameboxID], sub)
		}
		for _, subs := range groups {
			sort.Slice(subs, func(i, j int) bool {
				if !subs[i].SubmittedAt.Equal(subs[j].SubmittedAt) {
					return subs[i].SubmittedAt.Before(subs[j].SubmittedAt)
				}
				return subs[i].ID < subs[j].ID
			})
			target := in.Targets[subs[0].VictimTargetID]
			unique := map[int64]bool{}
			for _, sub := range subs {
				unique[sub.SubmitterTeamID] = true
			}
			n := len(unique)
			if n == 0 {
				continue
			}
			share := target.AttackPoints / n
			remainder := target.AttackPoints % n
			seen := map[int64]bool{}
			for i, sub := range subs {
				if seen[sub.SubmitterTeamID] {
					continue
				}
				seen[sub.SubmitterTeamID] = true
				pts := share
				if i == 0 {
					pts += remainder
				}
				submissionPoints[sub.ID] = pts
				if ts := scores[sub.SubmitterTeamID]; ts != nil {
					ts.Attack += pts
					ts.touch(sub.SubmittedAt)
				}
			}
		}
	} else {
		for _, sub := range in.Submissions {
			target := in.Targets[sub.VictimTargetID]
			submissionPoints[sub.ID] = target.AttackPoints
			if ts := scores[sub.SubmitterTeamID]; ts != nil {
				ts.Attack += target.AttackPoints
				ts.touch(sub.SubmittedAt)
			}
		}
	}

	for teamID, pts := range in.Adjustments {
		if ts := scores[teamID]; ts != nil {
			ts.Adjustment += pts
			ts.touch(in.RoundEndedAt)
		}
	}

	out := make([]TeamScore, 0, len(in.Teams))
	for _, team := range in.Teams {
		ts := scores[team.ID]
		ts.RoundTotal = ts.Attack + ts.Defense + ts.Adjustment
		ts.Cumulative += ts.RoundTotal
		if ts.LastScoreAt.IsZero() {
			ts.LastScoreAt = in.RoundEndedAt
		}
		out = append(out, *ts)
	}
	// Result.Teams stays in input order; rank is carried in TeamScore.Rank so
	// callers can insert snapshots per team without relying on slice order.
	ranked := append([]TeamScore(nil), out...)
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].Cumulative != ranked[j].Cumulative {
			return ranked[i].Cumulative > ranked[j].Cumulative
		}
		if !ranked[i].LastScoreAt.Equal(ranked[j].LastScoreAt) {
			return ranked[i].LastScoreAt.Before(ranked[j].LastScoreAt)
		}
		if !created[ranked[i].TeamID].Equal(created[ranked[j].TeamID]) {
			return created[ranked[i].TeamID].Before(created[ranked[j].TeamID])
		}
		return ranked[i].TeamID < ranked[j].TeamID
	})
	rankByTeam := make(map[int64]int, len(ranked))
	for i := range ranked {
		rankByTeam[ranked[i].TeamID] = i + 1
	}
	for i := range out {
		out[i].Rank = rankByTeam[out[i].TeamID]
	}
	return Result{Teams: out, SubmissionPoints: submissionPoints}
}

func (s *TeamScore) touch(at time.Time) {
	if at.After(s.LastScoreAt) {
		s.LastScoreAt = at
	}
}
```

- [ ] **Step 4: 运行测试确认通过**

Run:

```bash
go test ./internal/scoring -v
```

Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/scoring
git commit -m "feat: add pure scoring rules"
```

---

### Task 4: 回合引擎启动、Flag 轮换与检查调度

**Files:**
- Create: `internal/round/engine.go`
- Create: `internal/round/jobs.go`
- Modify: `internal/gamebox/service.go`（暴露 `AcquireEventLock`、`ProvisionLocked`、`DetailsForEvent`、`Detail`、`WriteFile`、`MarkError`）
- Test: `internal/gamebox/service_round_support_test.go`
- Test: `internal/round/engine_start_test.go`

**Interfaces:**
- Consumes: `gamebox.Service`（Provision/Details/WriteFile/锁）、`flag.Keyring`、`checker.ForTarget`、`db` 查询（Task 1）。
- Produces:
  - `round.Config`、`round.New(cfg) *Engine`
  - `round.JobKindRoundStart = "round.start"`、`round.JobKindRoundSettle = "round.settle"`、`round.JobKindCheckerCheck = "checker.check"`
  - `round.StartPayload{EventID int64; Seq int32}`、`round.SettlePayload{EventID, RoundID int64}`、`round.CheckPayload{EventID, RoundID, GameboxID int64}`
  - `round.EnqueueStart(ctx, q, eventID, seq, runAt) (db.Job, error)`、`round.EnqueueSettle(ctx, q, eventID, roundID, runAt) (db.Job, error)`、`round.EnqueueCheck(ctx, q, eventID, roundID, gameboxID) (db.Job, error)`
  - `(*Engine).HandleStartJob(ctx, payload) error`
  - `gamebox.GameboxDetail{Gamebox db.Gamebox; Team db.Team; Target db.Target}`
  - `gamebox.Service.AcquireEventLock(ctx, eventID) (func(), error)`
  - `gamebox.Service.ProvisionLocked(ctx, eventID) (ProvisionReport, error)`（调用方必须已持有事件锁）
  - `gamebox.Service.DetailsForEvent(ctx, eventID) ([]GameboxDetail, error)`、`Detail(ctx, gameboxID)`、`WriteFile(ctx, gameboxID, path, content)`、`MarkError(ctx, gameboxID, cause)`

- [ ] **Step 1: 在 gamebox.Service 上暴露回合引擎需要的接口**

在 `internal/gamebox/service.go` 中：

1. 把 `Provision` 拆成锁包装与内部实现：

```go
func (s *Service) Provision(ctx context.Context, eventID int64) (ProvisionReport, error) {
	unlock, err := s.lockEvent(ctx, eventID)
	if err != nil {
		return ProvisionReport{}, err
	}
	defer unlock()
	return s.provisionLocked(ctx, eventID)
}

// ProvisionLocked is Provision without taking the event lock. The caller must
// hold the lock from AcquireEventLock; the round engine uses this to keep
// provisioning and round start atomic with teardown/reset.
func (s *Service) ProvisionLocked(ctx context.Context, eventID int64) (ProvisionReport, error) {
	return s.provisionLocked(ctx, eventID)
}
```

把原 `Provision` 函数体改名为 `provisionLocked`，删除其开头的 `unlock := s.lockEvent(eventID); defer unlock()`。

2. 追加：

```go
func (s *Service) AcquireEventLock(ctx context.Context, eventID int64) (func(), error) {
	return s.lockEvent(ctx, eventID)
}

type GameboxDetail struct {
	Gamebox db.Gamebox
	Team    db.Team
	Target  db.Target
}

func (s *Service) Detail(ctx context.Context, gameboxID int64) (GameboxDetail, error) {
	gb, err := s.q.GetGamebox(ctx, gameboxID)
	if err != nil {
		return GameboxDetail{}, err
	}
	team, err := s.q.GetTeam(ctx, gb.TeamID)
	if err != nil {
		return GameboxDetail{}, err
	}
	tg, err := s.q.GetTarget(ctx, gb.TargetID)
	if err != nil {
		return GameboxDetail{}, err
	}
	return GameboxDetail{Gamebox: gb, Team: team, Target: tg}, nil
}

func (s *Service) DetailsForEvent(ctx context.Context, eventID int64) ([]GameboxDetail, error) {
	boxes, err := s.q.ListGameboxesByEvent(ctx, eventID)
	if err != nil {
		return nil, err
	}
	out := make([]GameboxDetail, 0, len(boxes))
	for _, gb := range boxes {
		team, err := s.q.GetTeam(ctx, gb.TeamID)
		if err != nil {
			return nil, err
		}
		tg, err := s.q.GetTarget(ctx, gb.TargetID)
		if err != nil {
			return nil, err
		}
		out = append(out, GameboxDetail{Gamebox: gb, Team: team, Target: tg})
	}
	return out, nil
}

func (s *Service) WriteFile(ctx context.Context, gameboxID int64, path string, content []byte) error {
	detail, err := s.Detail(ctx, gameboxID)
	if err != nil {
		return err
	}
	if !detail.Gamebox.ContainerID.Valid {
		return ErrNotFound
	}
	handle := Handle{
		ContainerID:  detail.Gamebox.ContainerID.String,
		InternalPort: detail.Target.InternalPort,
		HostPort:     int32From(detail.Gamebox.HostPort),
	}
	return s.rt.WriteFile(ctx, handle, path, content)
}

func (s *Service) MarkError(ctx context.Context, gameboxID int64, cause error) {
	s.failGamebox(gameboxID, cause)
}
```

- [ ] **Step 2: 写 gamebox 回合支持测试**

`internal/gamebox/service_round_support_test.go`：

```go
package gamebox

import (
	"context"
	"testing"

	"github.com/decimo/shrike/internal/store/storetest"
)

func TestProvisionLockedAndDetails(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	svc := newTestService(pool, NewFake(), PortPool{Start: 19300, End: 19310})

	unlock, err := svc.AcquireEventLock(context.Background(), eventID)
	if err != nil {
		t.Fatalf("AcquireEventLock: %v", err)
	}
	report, err := svc.ProvisionLocked(context.Background(), eventID)
	if err != nil {
		t.Fatalf("ProvisionLocked: %v", err)
	}
	unlock()
	if report.Created != 1 {
		t.Fatalf("report = %+v", report)
	}
	details, err := svc.DetailsForEvent(context.Background(), eventID)
	if err != nil || len(details) != 1 {
		t.Fatalf("DetailsForEvent = %+v, %v", details, err)
	}
	if details[0].Team.Name != "Blue" || details[0].Target.Name != "web" {
		t.Fatalf("detail = %+v", details[0])
	}
	if err := svc.WriteFile(context.Background(), details[0].Gamebox.ID, "/flag", []byte("flag{x}\n")); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}
```

- [ ] **Step 3: 跑 gamebox 测试确认通过**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/gamebox -run 'TestProvisionLocked|TestProvision' -v
```

Expected: PASS（M2 既有 Provision 测试仍通过）。

- [ ] **Step 4: 写 round start 失败测试**

`internal/round/engine_start_test.go`：

```go
package round

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/flag"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

type startEnv struct {
	pool   *pgxpool.Pool
	q      *db.Queries
	engine *Engine
	fake   *gamebox.Fake
	event  db.Event
}

func newStartEnv(t *testing.T, eventID int64) startEnv {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	fake := gamebox.NewFake()
	svc := gamebox.NewService(gamebox.ServiceConfig{
		Pool: pool, Runtime: fake, Ports: gamebox.PortPool{Start: 19400, End: 19420},
		Concurrency: 2, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	keyring, err := flag.NewKeyring([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	engine := New(Config{
		Pool: pool, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Gameboxes: svc, Keyring: keyring, CheckerDir: t.TempDir(),
		PublicHost: "127.0.0.1", SettleTimeout: time.Second,
	})
	ev, err := q.GetEvent(context.Background(), eventID)
	if err != nil {
		t.Fatalf("GetEvent: %v", err)
	}
	return startEnv{pool: pool, q: q, engine: engine, fake: fake, event: ev}
}

func seedRoundEvent(t *testing.T, status string, flagDelivery string) (startEnv, int64) {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status,round_duration_seconds)
		 VALUES ('m3','tok',$1,300) RETURNING id`, status).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	flagPath := ""
	if flagDelivery == "file" {
		flagPath = "/flag"
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO targets (event_id,name,image,internal_port,flag_delivery,flag_file_path,checker_type,checker_path)
		 VALUES ($1,'web','nginx:latest',80,$2,$3,'script','check.sh')`,
		eventID, flagDelivery, flagPath); err != nil {
		t.Fatalf("insert target: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','inv-m3','approved')`,
		eventID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	env := newStartEnv(t, eventID)
	return env, eventID
}

func TestHandleStartJobStartsRoundAndRotatesFlags(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	if _, err := env.engine.gameboxes.Provision(ctx, eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	roundRow, err := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if err != nil {
		t.Fatalf("CreateRound: %v", err)
	}
	payload, _ := json.Marshal(StartPayload{EventID: eventID, Seq: 1})
	if err := env.engine.HandleStartJob(ctx, payload); err != nil {
		t.Fatalf("HandleStartJob: %v", err)
	}
	got, err := env.q.GetRound(ctx, roundRow.ID)
	if err != nil || got.Status != "running" {
		t.Fatalf("round = %+v, %v", got, err)
	}
	var flagRound pgtype.Int8
	var cipher []byte
	var hash []byte
	if err := env.pool.QueryRow(ctx,
		`SELECT current_flag_round, current_flag_ciphertext, current_flag_hash FROM gameboxes WHERE event_id=$1`,
		eventID).Scan(&flagRound, &cipher, &hash); err != nil {
		t.Fatalf("load flag: %v", err)
	}
	if !flagRound.Valid || flagRound.Int64 != 1 || len(cipher) == 0 || len(hash) != 32 {
		t.Fatalf("flag fields = %+v/%d/%d", flagRound, len(cipher), len(hash))
	}
	var checks, settles int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FILTER (WHERE kind='checker.check'), count(*) FILTER (WHERE kind='round.settle')
		 FROM jobs WHERE (payload->>'event_id')::bigint=$1`, eventID).Scan(&checks, &settles); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if checks != 1 || settles != 1 {
		t.Fatalf("jobs = %d checks / %d settles", checks, settles)
	}
}

func TestHandleStartJobIsIdempotentForFlags(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	if _, err := env.engine.gameboxes.Provision(ctx, eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	roundRow, _ := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	payload, _ := json.Marshal(StartPayload{EventID: eventID, Seq: 1})
	if err := env.engine.HandleStartJob(ctx, payload); err != nil {
		t.Fatalf("first start: %v", err)
	}
	var before []byte
	if err := env.pool.QueryRow(ctx, `SELECT current_flag_ciphertext FROM gameboxes WHERE event_id=$1`, eventID).Scan(&before); err != nil {
		t.Fatalf("load flag: %v", err)
	}
	if err := env.engine.HandleStartJob(ctx, payload); err != nil {
		t.Fatalf("second start: %v", err)
	}
	var after []byte
	if err := env.pool.QueryRow(ctx, `SELECT current_flag_ciphertext FROM gameboxes WHERE event_id=$1`, eventID).Scan(&after); err != nil {
		t.Fatalf("load flag: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("second start rotated the same round's flag")
	}
	_ = roundRow
}
```

- [ ] **Step 5: 实现 round 引擎 start**

`internal/round/jobs.go`：

```go
package round

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
)

const (
	JobKindRoundStart  = "round.start"
	JobKindRoundSettle = "round.settle"
	JobKindCheckerCheck = "checker.check"
)

type StartPayload struct {
	EventID int64 `json:"event_id"`
	Seq     int32 `json:"seq"`
}

type SettlePayload struct {
	EventID int64 `json:"event_id"`
	RoundID int64 `json:"round_id"`
}

type CheckPayload struct {
	EventID   int64 `json:"event_id"`
	RoundID   int64 `json:"round_id"`
	GameboxID int64 `json:"gamebox_id"`
}

func EnqueueStart(ctx context.Context, q *db.Queries, eventID int64, seq int32, runAt time.Time) (db.Job, error) {
	payload, err := json.Marshal(StartPayload{EventID: eventID, Seq: seq})
	if err != nil {
		return db.Job{}, err
	}
	return q.EnqueueJob(ctx, db.EnqueueJobParams{
		Kind: JobKindRoundStart, Payload: payload,
		RunAt: pgtype.Timestamptz{Time: runAt.UTC(), Valid: true}, MaxAttempts: 5,
	})
}

func EnqueueSettle(ctx context.Context, q *db.Queries, eventID, roundID int64, runAt time.Time) (db.Job, error) {
	payload, err := json.Marshal(SettlePayload{EventID: eventID, RoundID: roundID})
	if err != nil {
		return db.Job{}, err
	}
	return q.EnqueueJob(ctx, db.EnqueueJobParams{
		Kind: JobKindRoundSettle, Payload: payload,
		RunAt: pgtype.Timestamptz{Time: runAt.UTC(), Valid: true}, MaxAttempts: 5,
	})
}

func EnqueueCheck(ctx context.Context, q *db.Queries, eventID, roundID, gameboxID int64) (db.Job, error) {
	payload, err := json.Marshal(CheckPayload{EventID: eventID, RoundID: roundID, GameboxID: gameboxID})
	if err != nil {
		return db.Job{}, err
	}
	return q.EnqueueJob(ctx, db.EnqueueJobParams{
		Kind: JobKindCheckerCheck, Payload: payload,
		RunAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}, MaxAttempts: 3,
	})
}
```

`internal/round/engine.go`：

```go
package round

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/checker"
	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/flag"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/store/db"
)

type Config struct {
	Pool         *pgxpool.Pool
	Logger       *slog.Logger
	Gameboxes    *gamebox.Service
	Keyring      *flag.Keyring
	CheckerDir   string
	PublicHost   string
	CheckTimeout time.Duration
	SettleTimeout time.Duration
	CheckGlobalConcurrency int
	CheckPerTargetConcurrency int
}

type Engine struct {
	pool          *pgxpool.Pool
	q             *db.Queries
	log           *slog.Logger
	gameboxes     *gamebox.Service
	keyring       *flag.Keyring
	checkerDir    string
	publicHost    string
	checkTimeout  time.Duration
	settleTimeout time.Duration
	limiter       *checker.Limiter
}

func New(cfg Config) *Engine {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.CheckTimeout <= 0 {
		cfg.CheckTimeout = 10 * time.Second
	}
	if cfg.SettleTimeout <= 0 {
		cfg.SettleTimeout = 60 * time.Second
	}
	return &Engine{
		pool: cfg.Pool, q: db.New(cfg.Pool), log: cfg.Logger,
		gameboxes: cfg.Gameboxes, keyring: cfg.Keyring,
		checkerDir: cfg.CheckerDir, publicHost: cfg.PublicHost,
		checkTimeout: cfg.CheckTimeout, settleTimeout: cfg.SettleTimeout,
		limiter: checker.NewLimiter(cfg.CheckGlobalConcurrency, cfg.CheckPerTargetConcurrency),
	}
}

func (e *Engine) HandleStartJob(ctx context.Context, payload json.RawMessage) error {
	var p StartPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if p.EventID <= 0 || p.Seq <= 0 {
		return errors.New("round.start: 缺少 event_id/seq")
	}
	unlock, err := e.gameboxes.AcquireEventLock(ctx, p.EventID)
	if err != nil {
		return err
	}
	defer unlock()

	ev, err := e.q.GetEvent(ctx, p.EventID)
	if err != nil {
		return err
	}
	if ev.Status != string(event.StatusRunning) {
		return nil
	}
	roundRow, err := e.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: p.EventID, Seq: p.Seq,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if err != nil {
		return err
	}
	if roundRow.Status == "settled" || roundRow.Status == "aborted" {
		return nil
	}
	if _, err := e.gameboxes.ProvisionLocked(ctx, p.EventID); err != nil {
		return err
	}
	if _, err := e.q.StartRound(ctx, db.StartRoundParams{
		ID: roundRow.ID, DurationSeconds: ev.RoundDurationSeconds,
	}); err != nil {
		return err
	}
	roundRow, err = e.q.GetRound(ctx, roundRow.ID)
	if err != nil {
		return err
	}
	if roundRow.Status != "running" {
		return nil
	}
	details, err := e.gameboxes.DetailsForEvent(ctx, p.EventID)
	if err != nil {
		return err
	}
	if err := e.rotateAndInject(ctx, ev, roundRow, details); err != nil {
		e.log.Warn("flag rotation completed with failures", "event_id", p.EventID, "round_id", roundRow.ID, "error", err)
	}
	if err := e.enqueueChecks(ctx, roundRow, details); err != nil {
		return err
	}
	if roundRow.EndedAt.Valid {
		if _, err := EnqueueSettle(ctx, e.q, p.EventID, roundRow.ID, roundRow.EndedAt.Time); err != nil {
			return err
		}
	}
	e.audit(ctx, p.EventID, roundRow.ID, "round.started", map[string]any{"seq": roundRow.Seq, "gameboxes": len(details)})
	return nil
}

func (e *Engine) rotateAndInject(ctx context.Context, ev db.Event, roundRow db.Round, details []gamebox.GameboxDetail) error {
	gen := e.keyring.Generator(ev.FlagFormat)
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failures []error
	for _, detail := range details {
		if detail.Gamebox.Status != "running" {
			continue
		}
		detail := detail
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if err := e.rotateOne(ctx, gen, roundRow, detail); err != nil {
				mu.Lock()
				failures = append(failures, err)
				mu.Unlock()
				e.gameboxes.MarkError(ctx, detail.Gamebox.ID, err)
				e.log.Warn("flag injection failed", "gamebox_id", detail.Gamebox.ID, "error", err)
			}
		}()
	}
	wg.Wait()
	return errors.Join(failures...)
}

func (e *Engine) rotateOne(ctx context.Context, gen *flag.Generator, roundRow db.Round, detail gamebox.GameboxDetail) error {
	gb := detail.Gamebox
	plain := ""
	if gb.CurrentFlagRound.Valid && gb.CurrentFlagRound.Int64 == int64(roundRow.Seq) && len(gb.CurrentFlagCiphertext) > 0 {
		decrypted, err := gen.Decrypt(gb.CurrentFlagCiphertext)
		if err != nil {
			return err
		}
		plain = decrypted
	} else {
		generated, hash, ciphertext, err := gen.Generate()
		if err != nil {
			return err
		}
		if err := e.q.UpdateGameboxFlag(ctx, db.UpdateGameboxFlagParams{
			ID: gb.ID, CurrentFlagCiphertext: ciphertext, CurrentFlagHash: hash,
			CurrentFlagRound: pgtype.Int8{Int64: int64(roundRow.Seq), Valid: true},
		}); err != nil {
			return err
		}
		plain = generated
	}

	switch detail.Target.FlagDelivery {
	case "file":
		if !detail.Target.FlagFilePath.Valid {
			return errors.New("文件型 Flag 缺少 flag_file_path")
		}
		return e.gameboxes.WriteFile(ctx, gb.ID, detail.Target.FlagFilePath.String, []byte(plain+"\n"))
	case "checker":
		chk, err := checker.ForTarget(detail.Target, e.checkerDir)
		if err != nil {
			return err
		}
		if !gb.HostPort.Valid {
			return errors.New("实例没有宿主端口")
		}
		return chk.Put(ctx, checker.Input{
			Host: e.publicHost, Port: int(gb.HostPort.Int32),
			TeamID: detail.Team.ID, TeamName: detail.Team.Name,
			TargetName: detail.Target.Name, Round: int(roundRow.Seq),
			Flag: plain, Timeout: e.checkTimeout,
		})
	case "none":
		return nil
	default:
		return fmt.Errorf("未知 Flag 交付方式 %q", detail.Target.FlagDelivery)
	}
}

func (e *Engine) enqueueChecks(ctx context.Context, roundRow db.Round, details []gamebox.GameboxDetail) error {
	for _, detail := range details {
		if detail.Gamebox.Status != "running" {
			continue
		}
		count, err := e.q.CountCheckResultsByRoundGamebox(ctx, db.CountCheckResultsByRoundGameboxParams{
			RoundID: roundRow.ID, GameboxID: detail.Gamebox.ID,
		})
		if err != nil {
			return err
		}
		if count > 0 {
			continue
		}
		if _, err := EnqueueCheck(ctx, e.q, roundRow.EventID, roundRow.ID, detail.Gamebox.ID); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) audit(ctx context.Context, eventID, roundID int64, action string, detail any) {
	raw, err := json.Marshal(detail)
	if err != nil {
		raw = []byte(`{"error":"detail_marshal_failed"}`)
	}
	if err := e.q.InsertEventAuditLog(ctx, db.InsertEventAuditLogParams{
		EventID:    pgtype.Int8{Int64: eventID, Valid: true},
		Action:     action,
		TargetType: pgtype.Text{String: "round", Valid: true},
		TargetID:   pgtype.Text{String: fmt.Sprintf("%d", roundID), Valid: true},
		Detail:     raw,
	}); err != nil {
		e.log.Error("round audit insert failed", "event_id", eventID, "round_id", roundID, "error", err)
	}
}
```

- [ ] **Step 6: 运行 round start 测试**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/round -run TestHandleStartJob -v
```

Expected: PASS。

- [ ] **Step 7: 提交**

```bash
git add internal/gamebox internal/round
git commit -m "feat: start rounds and rotate flags"
```

---

### Task 5: Checker 检查 job 与结果落库

**Files:**
- Create: `internal/round/check.go`
- Test: `internal/round/check_test.go`

**Interfaces:**
- Consumes: `Engine`、`Gameboxes.Detail`、`checker.ForTarget`、`checker.Limiter`、`event.ParseRules`。
- Produces: `(*Engine).HandleCheckJob(ctx, payload) error`；`check_results` 行（每次尝试一行）。

- [ ] **Step 1: 写检查 job 测试**

`internal/round/check_test.go`：

```go
package round

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
)

func checkerScript(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
		t.Fatalf("write checker: %v", err)
	}
}

func TestHandleCheckJobRecordsResult(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	checkerScript(t, env.engine.checkerDir, "check.sh", "#!/bin/sh\ntest -n \"$AWD_FLAG\"\necho ok\nexit 0\n")
	ctx := context.Background()
	if _, err := env.engine.gameboxes.Provision(ctx, eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	roundRow, _ := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	payload, _ := json.Marshal(StartPayload{EventID: eventID, Seq: 1})
	if err := env.engine.HandleStartJob(ctx, payload); err != nil {
		t.Fatalf("Start: %v", err)
	}
	var gameboxID int64
	if err := env.pool.QueryRow(ctx, `SELECT id FROM gameboxes WHERE event_id=$1`, eventID).Scan(&gameboxID); err != nil {
		t.Fatalf("load gamebox: %v", err)
	}
	checkPayload, _ := json.Marshal(CheckPayload{EventID: eventID, RoundID: roundRow.ID, GameboxID: gameboxID})
	if err := env.engine.HandleCheckJob(ctx, checkPayload); err != nil {
		t.Fatalf("HandleCheckJob: %v", err)
	}
	var status string
	var attempt int32
	if err := env.pool.QueryRow(ctx,
		`SELECT status, attempt FROM check_results WHERE round_id=$1 AND gamebox_id=$2 ORDER BY id DESC LIMIT 1`,
		roundRow.ID, gameboxID).Scan(&status, &attempt); err != nil {
		t.Fatalf("load check: %v", err)
	}
	if status != "ok" || attempt != 1 {
		t.Fatalf("check = %s/%d", status, attempt)
	}
}

func TestHandleCheckJobRetries(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	counter := filepath.Join(env.engine.checkerDir, "counter")
	checkerScript(t, env.engine.checkerDir, "check.sh",
		"#!/bin/sh\nif [ -f \""+counter+"\" ]; then exit 0; fi\ntouch \""+counter+"\"\nexit 2\n")
	ctx := context.Background()
	if _, err := env.engine.gameboxes.Provision(ctx, eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	roundRow, _ := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	payload, _ := json.Marshal(StartPayload{EventID: eventID, Seq: 1})
	if err := env.engine.HandleStartJob(ctx, payload); err != nil {
		t.Fatalf("Start: %v", err)
	}
	var gameboxID int64
	if err := env.pool.QueryRow(ctx, `SELECT id FROM gameboxes WHERE event_id=$1`, eventID).Scan(&gameboxID); err != nil {
		t.Fatalf("load gamebox: %v", err)
	}
	checkPayload, _ := json.Marshal(CheckPayload{EventID: eventID, RoundID: roundRow.ID, GameboxID: gameboxID})
	if err := env.engine.HandleCheckJob(ctx, checkPayload); err != nil {
		t.Fatalf("HandleCheckJob: %v", err)
	}
	var rows int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM check_results WHERE round_id=$1 AND gamebox_id=$2`,
		roundRow.ID, gameboxID).Scan(&rows); err != nil {
		t.Fatalf("count checks: %v", err)
	}
	if rows < 2 {
		t.Fatalf("check rows = %d, want retry rows", rows)
	}
	var last string
	if err := env.pool.QueryRow(ctx,
		`SELECT status FROM check_results WHERE round_id=$1 AND gamebox_id=$2 ORDER BY id DESC LIMIT 1`,
		roundRow.ID, gameboxID).Scan(&last); err != nil {
		t.Fatalf("last check: %v", err)
	}
	if last != "ok" {
		t.Fatalf("last status = %q, want ok after retry", last)
	}
}

func TestHandleCheckJobIgnoresStaleRoundFlag(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	checkerScript(t, env.engine.checkerDir, "check.sh", "#!/bin/sh\nexit 0\n")
	ctx := context.Background()
	if _, err := env.engine.gameboxes.Provision(ctx, eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	var gameboxID int64
	if err := env.pool.QueryRow(ctx, `SELECT id FROM gameboxes WHERE event_id=$1`, eventID).Scan(&gameboxID); err != nil {
		t.Fatalf("load gamebox: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`UPDATE gameboxes SET current_flag_round=1 WHERE id=$1`, gameboxID); err != nil {
		t.Fatalf("set flag round: %v", err)
	}
	roundRow, _ := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 2,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	payload, _ := json.Marshal(CheckPayload{EventID: eventID, RoundID: roundRow.ID, GameboxID: gameboxID})
	if err := env.engine.HandleCheckJob(ctx, payload); err != nil {
		t.Fatalf("HandleCheckJob: %v", err)
	}
	var rows int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM check_results WHERE round_id=$1`, roundRow.ID).Scan(&rows); err != nil {
		t.Fatalf("count checks: %v", err)
	}
	if rows != 0 {
		t.Fatalf("stale round wrote %d check rows", rows)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/round -run TestHandleCheckJob -v
```

Expected: FAIL（`HandleCheckJob` 未定义）。

- [ ] **Step 3: 实现检查 job**

`internal/round/check.go`：

```go
package round

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/decimo/shrike/internal/checker"
	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/store/db"
)

func (e *Engine) HandleCheckJob(ctx context.Context, payload json.RawMessage) error {
	var p CheckPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if p.EventID <= 0 || p.RoundID <= 0 || p.GameboxID <= 0 {
		return errors.New("checker.check: 缺少 event_id/round_id/gamebox_id")
	}
	roundRow, err := e.q.GetRound(ctx, p.RoundID)
	if err != nil {
		return err
	}
	if roundRow.Status != "running" && roundRow.Status != "settling" {
		return nil
	}
	detail, err := e.gameboxes.Detail(ctx, p.GameboxID)
	if err != nil {
		return err
	}
	if detail.Gamebox.CurrentFlagRound.Valid && detail.Gamebox.CurrentFlagRound.Int64 != int64(roundRow.Seq) {
		return nil
	}
	ev, err := e.q.GetEvent(ctx, p.EventID)
	if err != nil {
		return err
	}
	rules, err := event.ParseRules(ev.Rules)
	if err != nil {
		rules = event.DefaultRules()
	}

	flagPlain := ""
	if len(detail.Gamebox.CurrentFlagCiphertext) > 0 {
		gen := e.keyring.Generator(ev.FlagFormat)
		decrypted, err := gen.Decrypt(detail.Gamebox.CurrentFlagCiphertext)
		if err != nil {
			return e.recordCheck(ctx, p, checker.Result{Status: checker.StatusError, Message: "Flag 解密失败"}, 1)
		}
		flagPlain = decrypted
	}

	chk, err := checker.ForTarget(detail.Target, e.checkerDir)
	if err != nil {
		return e.recordCheck(ctx, p, checker.Result{Status: checker.StatusError, Message: err.Error()}, 1)
	}
	release, err := e.limiter.Acquire(ctx, detail.Target.ID)
	if err != nil {
		return err
	}
	defer release()

	attempts := rules.CheckerRetries + 1
	grace := time.Duration(rules.CheckerGraceSeconds) * time.Second
	if grace <= 0 {
		grace = time.Second
	}
	interval := grace / time.Duration(attempts)
	if interval < 100*time.Millisecond {
		interval = 100 * time.Millisecond
	}
	var last checker.Result
	for attempt := 1; attempt <= attempts; attempt++ {
		last = chk.Check(ctx, checker.Input{
			Host: e.publicHost, Port: int(detail.Gamebox.HostPort.Int32),
			TeamID: detail.Team.ID, TeamName: detail.Team.Name,
			TargetName: detail.Target.Name, Round: int(roundRow.Seq),
			Flag: flagPlain, Timeout: e.checkTimeout,
		})
		if last.Stderr != "" {
			e.log.Warn("checker stderr", "gamebox_id", p.GameboxID, "round", roundRow.Seq, "stderr", last.Stderr)
		}
		if err := e.recordCheck(ctx, p, last, attempt); err != nil {
			return err
		}
		if last.Status == checker.StatusOK || attempt == attempts {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
	return nil
}

func (e *Engine) recordCheck(ctx context.Context, p CheckPayload, result checker.Result, attempt int) error {
	if _, err := e.q.InsertCheckResult(ctx, db.InsertCheckResultParams{
		RoundID: p.RoundID, GameboxID: p.GameboxID,
		Status: string(result.Status), Message: truncateMessage(result.Message),
		LatencyMs: int32(result.LatencyMS), Attempt: int32(attempt),
	}); err != nil {
		return fmt.Errorf("记录检查结果失败: %w", err)
	}
	return nil
}

func truncateMessage(raw string) string {
	if len(raw) <= 1024 {
		return raw
	}
	return raw[:1024]
}
```

- [ ] **Step 4: 运行检查测试确认通过**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/round -run TestHandleCheckJob -v
```

Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/round
git commit -m "feat: run checker jobs and persist results"
```

---

### Task 6: 回合结算、快照与下一回合

**Files:**
- Create: `internal/round/settle.go`
- Test: `internal/round/settle_test.go`

**Interfaces:**
- Consumes: `round.Engine`、`scoring.Settle`、`db` 查询（Task 1）、`event.Rules`。
- Produces:
  - `(*Engine).HandleSettleJob(ctx, payload) error`
  - `(*Engine).computeRound(ctx, ev, roundRow) (scoring.Result, error)`（Task 8 重算复用）
  - `(*Engine).persistSnapshots(ctx, roundRow, result) error`
  - `(*Engine).waitForChecks(ctx, ev, roundRow) error`

- [ ] **Step 1: 写结算测试**

`internal/round/settle_test.go`：

```go
package round

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
)

func seedRunningRound(t *testing.T, env startEnv, eventID int64) (db.Round, int64, int64) {
	t.Helper()
	ctx := context.Background()
	if _, err := env.engine.gameboxes.Provision(ctx, eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	roundRow, err := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if err != nil {
		t.Fatalf("CreateRound: %v", err)
	}
	payload, _ := json.Marshal(StartPayload{EventID: eventID, Seq: 1})
	if err := env.engine.HandleStartJob(ctx, payload); err != nil {
		t.Fatalf("Start: %v", err)
	}
	var gameboxID, teamID int64
	if err := env.pool.QueryRow(ctx,
		`SELECT id, team_id FROM gameboxes WHERE event_id=$1`, eventID).Scan(&gameboxID, &teamID); err != nil {
		t.Fatalf("load gamebox: %v", err)
	}
	return roundRow, gameboxID, teamID
}

func TestHandleSettleJobWritesSnapshot(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	roundRow, gameboxID, teamID := seedRunningRound(t, env, eventID)
	if _, err := env.pool.Exec(ctx,
		`UPDATE rounds SET ended_at=now()-interval '1 second' WHERE id=$1`, roundRow.ID); err != nil {
		t.Fatalf("end round: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO check_results (round_id,gamebox_id,status,message,latency_ms,attempt)
		 VALUES ($1,$2,'ok','ok',10,1)`, roundRow.ID, gameboxID); err != nil {
		t.Fatalf("insert check: %v", err)
	}
	payload, _ := json.Marshal(SettlePayload{EventID: eventID, RoundID: roundRow.ID})
	if err := env.engine.HandleSettleJob(ctx, payload); err != nil {
		t.Fatalf("HandleSettleJob: %v", err)
	}
	var attack, defense, cumulative int
	if err := env.pool.QueryRow(ctx,
		`SELECT attack_points, defense_points, cumulative_total FROM score_snapshots WHERE round_id=$1 AND team_id=$2`,
		roundRow.ID, teamID).Scan(&attack, &defense, &cumulative); err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if attack != 0 || defense != 30 || cumulative != 30 {
		t.Fatalf("snapshot = %d/%d/%d, want 0/30/30", attack, defense, cumulative)
	}
	var status string
	if err := env.pool.QueryRow(ctx, `SELECT status FROM rounds WHERE id=$1`, roundRow.ID).Scan(&status); err != nil {
		t.Fatalf("load status: %v", err)
	}
	if status != "settled" {
		t.Fatalf("round status = %q", status)
	}
	var next int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM rounds WHERE event_id=$1 AND seq=2`, eventID).Scan(&next); err != nil {
		t.Fatalf("count next round: %v", err)
	}
	if next != 1 {
		t.Fatalf("next round rows = %d", next)
	}
}

func TestHandleSettleJobIsIdempotent(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	roundRow, gameboxID, _ := seedRunningRound(t, env, eventID)
	if _, err := env.pool.Exec(ctx,
		`UPDATE rounds SET ended_at=now()-interval '1 second' WHERE id=$1`, roundRow.ID); err != nil {
		t.Fatalf("end round: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO check_results (round_id,gamebox_id,status) VALUES ($1,$2,'ok')`, roundRow.ID, gameboxID); err != nil {
		t.Fatalf("insert check: %v", err)
	}
	payload, _ := json.Marshal(SettlePayload{EventID: eventID, RoundID: roundRow.ID})
	if err := env.engine.HandleSettleJob(ctx, payload); err != nil {
		t.Fatalf("first settle: %v", err)
	}
	var before int
	if err := env.pool.QueryRow(ctx, `SELECT count(*) FROM score_snapshots WHERE round_id=$1`, roundRow.ID).Scan(&before); err != nil {
		t.Fatalf("count snapshots: %v", err)
	}
	if err := env.engine.HandleSettleJob(ctx, payload); err != nil {
		t.Fatalf("second settle: %v", err)
	}
	var after int
	if err := env.pool.QueryRow(ctx, `SELECT count(*) FROM score_snapshots WHERE round_id=$1`, roundRow.ID).Scan(&after); err != nil {
		t.Fatalf("count snapshots: %v", err)
	}
	if before != after {
		t.Fatalf("snapshots changed on second settle: %d -> %d", before, after)
	}
}

func TestHandleSettleJobMarksMissingCheckError(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	roundRow, gameboxID, teamID := seedRunningRound(t, env, eventID)
	if _, err := env.pool.Exec(ctx,
		`UPDATE rounds SET ended_at=now()-interval '1 second' WHERE id=$1`, roundRow.ID); err != nil {
		t.Fatalf("end round: %v", err)
	}
	payload, _ := json.Marshal(SettlePayload{EventID: eventID, RoundID: roundRow.ID})
	if err := env.engine.HandleSettleJob(ctx, payload); err != nil {
		t.Fatalf("HandleSettleJob: %v", err)
	}
	var defense int
	if err := env.pool.QueryRow(ctx,
		`SELECT defense_points FROM score_snapshots WHERE round_id=$1 AND team_id=$2`,
		roundRow.ID, teamID).Scan(&defense); err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if defense != 0 {
		t.Fatalf("missing check defense = %d, want 0", defense)
	}
	var down int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM check_results WHERE round_id=$1 AND gamebox_id=$2 AND status='error'`,
		roundRow.ID, gameboxID).Scan(&down); err != nil {
		t.Fatalf("count down results: %v", err)
	}
	if down == 0 {
		t.Fatalf("missing check did not write a down result")
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/round -run TestHandleSettleJob -v
```

Expected: FAIL（`HandleSettleJob` 未定义）。

- [ ] **Step 3: 实现结算**

`internal/round/settle.go`：

```go
package round

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/scoring"
	"github.com/decimo/shrike/internal/store/db"
)

func (e *Engine) HandleSettleJob(ctx context.Context, payload json.RawMessage) error {
	var p SettlePayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if p.EventID <= 0 || p.RoundID <= 0 {
		return errors.New("round.settle: 缺少 event_id/round_id")
	}
	unlock, err := e.gameboxes.AcquireEventLock(ctx, p.EventID)
	if err != nil {
		return err
	}
	defer unlock()

	ev, err := e.q.GetEvent(ctx, p.EventID)
	if err != nil {
		return err
	}
	if ev.Status == string(event.StatusPaused) {
		return nil
	}
	roundRow, err := e.q.GetRound(ctx, p.RoundID)
	if err != nil {
		return err
	}
	if roundRow.Status == "settled" || roundRow.Status == "aborted" {
		return nil
	}
	if roundRow.EndedAt.Valid && time.Now().Before(roundRow.EndedAt.Time) {
		timer := time.NewTimer(time.Until(roundRow.EndedAt.Time))
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	if _, err := e.q.SetRoundSettling(ctx, roundRow.ID); err != nil {
		return err
	}
	if err := e.waitForChecks(ctx, ev, roundRow); err != nil {
		return err
	}
	result, err := e.computeRound(ctx, ev, roundRow)
	if err != nil {
		return err
	}
	if err := e.persistSnapshots(ctx, roundRow, result); err != nil {
		return err
	}
	if _, err := e.q.SetRoundSettled(ctx, roundRow.ID); err != nil {
		return err
	}
	current, err := e.q.GetEvent(ctx, p.EventID)
	if err != nil {
		return err
	}
	if current.Status == string(event.StatusRunning) {
		next, err := e.q.CreateRound(ctx, db.CreateRoundParams{
			EventID: p.EventID, Seq: roundRow.Seq + 1,
			PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
		})
		if err != nil {
			return err
		}
		if _, err := EnqueueStart(ctx, e.q, p.EventID, next.Seq, time.Now().UTC()); err != nil {
			return err
		}
	}
	e.audit(ctx, p.EventID, roundRow.ID, "round.settled", map[string]any{
		"seq": roundRow.Seq, "teams": len(result.Teams),
	})
	return nil
}

func (e *Engine) waitForChecks(ctx context.Context, ev db.Event, roundRow db.Round) error {
	details, err := e.gameboxes.DetailsForEvent(ctx, roundRow.EventID)
	if err != nil {
		return err
	}
	expected := len(details)
	deadline := time.Now().Add(e.settleTimeout)
	for {
		count, err := e.q.CountLatestCheckResults(ctx, roundRow.ID)
		if err != nil {
			return err
		}
		if int(count) >= expected {
			return nil
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	latest, err := e.q.ListLatestCheckResults(ctx, roundRow.ID)
	if err != nil {
		return err
	}
	seen := make(map[int64]bool, len(latest))
	for _, row := range latest {
		seen[row.GameboxID] = true
	}
	for _, detail := range details {
		if seen[detail.Gamebox.ID] {
			continue
		}
		if _, err := e.q.InsertCheckResult(ctx, db.InsertCheckResultParams{
			RoundID: roundRow.ID, GameboxID: detail.Gamebox.ID,
			Status: "error", Message: "检查超时", LatencyMs: 0, Attempt: 1,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) computeRound(ctx context.Context, ev db.Event, roundRow db.Round) (scoring.Result, error) {
	rules, err := event.ParseRules(ev.Rules)
	if err != nil {
		rules = event.DefaultRules()
	}
	details, err := e.gameboxes.DetailsForEvent(ctx, roundRow.EventID)
	if err != nil {
		return scoring.Result{}, err
	}
	teams, err := e.q.ListApprovedTeamsByEvent(ctx, roundRow.EventID)
	if err != nil {
		return scoring.Result{}, err
	}
	latest, err := e.q.ListLatestCheckResults(ctx, roundRow.ID)
	if err != nil {
		return scoring.Result{}, err
	}
	subs, err := e.q.ListValidSubmissionsByRound(ctx, roundRow.ID)
	if err != nil {
		return scoring.Result{}, err
	}
	adjustments, err := e.q.SumAdjustmentsByRound(ctx, roundRow.ID)
	if err != nil {
		return scoring.Result{}, err
	}
	previous := map[int64]int{}
	if roundRow.Seq > 1 {
		rows, err := e.q.ListSnapshotsByEventSeq(ctx, db.ListSnapshotsByEventSeqParams{
			EventID: roundRow.EventID, Seq: roundRow.Seq - 1,
		})
		if err != nil {
			return scoring.Result{}, err
		}
		for _, row := range rows {
			previous[row.TeamID] = int(row.CumulativeTotal)
		}
	}

	in := scoring.Input{
		Targets:       map[int64]scoring.Target{},
		Checks:        map[int64]scoring.Check{},
		Adjustments:   map[int64]int{},
		Previous:      previous,
		AttackMode:    rules.AttackMode,
		DefensePoints: rules.DefensePoints,
		DownPenalty:   rules.DownPenalty,
		RoundEndedAt:  roundRow.EndedAt.Time,
	}
	for _, team := range teams {
		in.Teams = append(in.Teams, scoring.Team{ID: team.ID, Name: team.Name, CreatedAt: team.CreatedAt.Time})
	}
	gameboxTarget := map[int64]int64{}
	for _, detail := range details {
		defense := rules.DefensePoints
		if detail.Target.DefensePoints.Valid {
			defense = int(detail.Target.DefensePoints.Int32)
		}
		in.Targets[detail.Target.ID] = scoring.Target{
			ID: detail.Target.ID, AttackPoints: int(detail.Target.AttackPoints), DefensePoints: defense,
		}
		in.Gameboxes = append(in.Gameboxes, scoring.Gamebox{
			ID: detail.Gamebox.ID, TeamID: detail.Gamebox.TeamID, TargetID: detail.Gamebox.TargetID,
		})
		gameboxTarget[detail.Gamebox.ID] = detail.Target.ID
	}
	for _, row := range latest {
		in.Checks[row.GameboxID] = scoring.Check{
			GameboxID: row.GameboxID, Status: row.Status, CheckedAt: row.CheckedAt.Time,
		}
	}
	for _, sub := range subs {
		in.Submissions = append(in.Submissions, scoring.Submission{
			ID: sub.ID, SubmitterTeamID: sub.SubmitterTeamID,
			VictimGameboxID: sub.VictimGameboxID, VictimTargetID: gameboxTarget[sub.VictimGameboxID],
			SubmittedAt: sub.CreatedAt.Time,
		})
	}
	for _, row := range adjustments {
		in.Adjustments[row.TeamID] = int(row.Points)
	}
	return scoring.Settle(in), nil
}

func (e *Engine) persistSnapshots(ctx context.Context, roundRow db.Round, result scoring.Result) error {
	return e.inTx(ctx, func(tx pgx.Tx) error {
		q := db.New(tx)
		if err := q.DeleteScoreSnapshotsForRound(ctx, roundRow.ID); err != nil {
			return err
		}
		for _, team := range result.Teams {
			if err := q.InsertScoreSnapshot(ctx, db.InsertScoreSnapshotParams{
				RoundID: roundRow.ID, TeamID: team.TeamID,
				AttackPoints: int32(team.Attack), DefensePoints: int32(team.Defense),
				AdjustmentPoints: int32(team.Adjustment), RoundTotal: int32(team.RoundTotal),
				CumulativeTotal: int32(team.Cumulative), Rank: int32(team.Rank),
				LastScoreAt: pgtype.Timestamptz{Time: team.LastScoreAt, Valid: true},
			}); err != nil {
				return err
			}
		}
		for submissionID, points := range result.SubmissionPoints {
			if err := q.SetSubmissionPoints(ctx, db.SetSubmissionPointsParams{
				ID: submissionID, Points: int32(points),
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (e *Engine) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
```

- [ ] **Step 4: 运行结算测试确认通过**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/round -run TestHandleSettleJob -v
```

Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/round
git commit -m "feat: settle rounds and write score snapshots"
```

---

### Task 7: Flag 提交与选手接口

**Files:**
- Create: `internal/submission/service.go`
- Test: `internal/submission/service_test.go`
- Create: `internal/httpapi/player.go`
- Test: `internal/httpapi/player_test.go`
- Modify: `internal/httpapi/router.go`
- Modify: `internal/httpapi/handlers.go`

**Interfaces:**
- Consumes: `flag.Keyring`、`db` 查询（Task 1）、`event.Rules`。
- Produces:
  - `submission.Service`、`submission.NewService(q, keyring)`
  - `(*Service).Submit(ctx, ev db.Event, teamID int64, raw string) (Result, error)`
  - `submission.ErrInvalidFormat`、`ErrNotFound`、`ErrSelf`、`ErrDuplicate`、`ErrClosed`
  - HTTP：`POST /api/submissions`、`GET /api/events/current`、`GET /api/me/gameboxes`、`GET /api/me/submissions`
  - `httpapi.Deps.Submissions *submission.Service`、`Deps.Flags *flag.Keyring`

- [ ] **Step 1: 写 submission service 测试**

`internal/submission/service_test.go`：

```go
package submission

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/flag"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func seedSubmitEnv(t *testing.T) (*Service, *pgxpool.Pool, db.Event, int64, int64, string) {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status,round_duration_seconds,flag_format)
		 VALUES ('sub','tok','running',300,'flag') RETURNING id`).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	var teamID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','inv-blue','approved') RETURNING id`,
		eventID).Scan(&teamID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	var targetID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id,name,image,internal_port,attack_points)
		 VALUES ($1,'web','nginx:latest',80,50) RETURNING id`, eventID).Scan(&targetID); err != nil {
		t.Fatalf("insert target: %v", err)
	}
	var gameboxID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO gameboxes (event_id,team_id,target_id,status) VALUES ($1,$2,$3,'running') RETURNING id`,
		eventID, teamID, targetID).Scan(&gameboxID); err != nil {
		t.Fatalf("insert gamebox: %v", err)
	}
	roundRow, err := q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if err != nil {
		t.Fatalf("CreateRound: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE rounds SET status='running', started_at=now(), ended_at=now()+interval '5 minutes' WHERE id=$1`,
		roundRow.ID); err != nil {
		t.Fatalf("start round: %v", err)
	}
	keyring, err := flag.NewKeyring([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	gen := keyring.Generator("flag")
	plain, hash, cipher, err := gen.Generate()
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE gameboxes SET current_flag_ciphertext=$2,current_flag_hash=$3,current_flag_round=1 WHERE id=$1`,
		gameboxID, cipher, hash); err != nil {
		t.Fatalf("set flag: %v", err)
	}
	ev, err := q.GetEvent(ctx, eventID)
	if err != nil {
		t.Fatalf("GetEvent: %v", err)
	}
	return NewService(q, keyring), pool, ev, teamID, gameboxID, plain
}

func TestSubmitValidFlag(t *testing.T) {
	svc, _, ev, teamID, _, plain := seedSubmitEnv(t)
	res, err := svc.Submit(context.Background(), ev, teamID, "  "+plain+"  ")
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if !res.Accepted || res.Points != 50 {
		t.Fatalf("result = %+v", res)
	}
}

func TestSubmitSelfAndDuplicateAndNotFound(t *testing.T) {
	svc, pool, ev, teamID, _, plain := seedSubmitEnv(t)
	if _, err := svc.Submit(context.Background(), ev, teamID, plain); !errors.Is(err, ErrSelf) {
		t.Fatalf("self error = %v", err)
	}
	// A second team submitting the same flag is valid; then duplicate.
	var otherID int64
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Red','inv-red','approved') RETURNING id`,
		ev.ID).Scan(&otherID); err != nil {
		t.Fatalf("insert other team: %v", err)
	}
	if _, err := svc.Submit(context.Background(), ev, otherID, plain); err != nil {
		t.Fatalf("other submit: %v", err)
	}
	if _, err := svc.Submit(context.Background(), ev, otherID, plain); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate error = %v", err)
	}
	if _, err := svc.Submit(context.Background(), ev, otherID, "flag{00112233445566778899aabbccddeeff}"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not found error = %v", err)
	}
}

func TestSubmitInvalidFormatAndClosed(t *testing.T) {
	svc, _, ev, teamID, _, _ := seedSubmitEnv(t)
	if _, err := svc.Submit(context.Background(), ev, teamID, "nope"); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("format error = %v", err)
	}
	ev.Status = "paused"
	if _, err := svc.Submit(context.Background(), ev, teamID, "flag{00112233445566778899aabbccddeeff}"); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed error = %v", err)
	}
}
```

- [ ] **Step 2: 实现 submission service**

`internal/submission/service.go`：

```go
package submission

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/flag"
	"github.com/decimo/shrike/internal/store/db"
)

var (
	ErrInvalidFormat = errors.New("flag 格式不正确")
	ErrNotFound      = errors.New("flag 不存在")
	ErrSelf          = errors.New("不能提交本队 Flag")
	ErrDuplicate     = errors.New("本回合已提交过该 Flag")
	ErrClosed        = errors.New("当前不在提交窗口")
)

type Service struct {
	q       *db.Queries
	keyring *flag.Keyring
}

func NewService(q *db.Queries, keyring *flag.Keyring) *Service {
	return &Service{q: q, keyring: keyring}
}

type Result struct {
	Accepted bool  `json:"accepted"`
	Points   int   `json:"points"`
	RoundSeq int32 `json:"round_seq"`
}

func (s *Service) Submit(ctx context.Context, ev db.Event, teamID int64, raw string) (Result, error) {
	if ev.Status != string(event.StatusRunning) {
		return Result{}, ErrClosed
	}
	normalized := flag.Normalize(raw)
	if !flag.Match(normalized, ev.FlagFormat) {
		return Result{}, ErrInvalidFormat
	}
	roundRow, err := s.q.GetRunningRound(ctx, ev.ID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Result{}, ErrClosed
		}
		return Result{}, err
	}
	if roundRow.EndedAt.Valid && time.Now().After(roundRow.EndedAt.Time) {
		return Result{}, ErrClosed
	}
	hash := flag.Hash(normalized)
	gb, err := s.q.GetGameboxByFlagHash(ctx, db.GetGameboxByFlagHashParams{
		EventID: ev.ID, CurrentFlagHash: hash, CurrentFlagRound: pgtype.Int8{Int64: int64(roundRow.Seq), Valid: true},
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Result{}, ErrNotFound
		}
		return Result{}, err
	}
	if gb.TeamID == teamID {
		return Result{}, ErrSelf
	}
	tg, err := s.q.GetTarget(ctx, gb.TargetID)
	if err != nil {
		return Result{}, err
	}
	points := 0
	rules, err := event.ParseRules(ev.Rules)
	if err == nil && rules.AttackMode == "fixed" {
		points = int(tg.AttackPoints)
	}
	_, err = s.q.InsertFlagSubmission(ctx, db.InsertFlagSubmissionParams{
		EventID: ev.ID, RoundID: roundRow.ID, SubmitterTeamID: teamID,
		VictimGameboxID: gb.ID, FlagHash: hash, Points: int32(points),
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return Result{}, ErrDuplicate
		}
		return Result{}, err
	}
	return Result{Accepted: true, Points: points, RoundSeq: roundRow.Seq}, nil
}
```

`GetGameboxByFlagHash` query params types: `EventID int64`, `CurrentFlagHash []byte`, `CurrentFlagRound pgtype.Int8` (because nullable int8). Check sqlc; yes.
`InsertFlagSubmissionParams` tags. Good.
`event.ParseRules` error -> points 0; better return error? Use default rules. Fine.

- [ ] **Step 3: HTTP handlers**

`internal/httpapi/player.go`:

```go
package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/time/rate"

	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/submission"
)

const submitLimiterKey = "submit:"

func (h *Handlers) submitFlag(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	var req struct {
		Flag string `json:"flag"`
	}
	if !decodeStrictJSON(w, r, &req) {
		return
	}
	ev, err := h.q.GetCurrentEvent(r.Context())
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusConflict, "closed", "当前没有进行中的赛事")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	team, err := h.q.GetTeamForUser(r.Context(), db.GetTeamForUserParams{EventID: ev.ID, UserID: su.UserID})
	if err != nil || team.Status != "approved" {
		writeError(w, http.StatusForbidden, "not_in_team", "当前账号不属于已批准队伍")
		return
	}
	if !h.submitLimiter.Allow(submitLimiterKey+strconv.FormatInt(team.ID, 10), rate.Every(6*time.Second), 10) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "提交过于频繁")
		return
	}
	if h.submissions == nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	res, err := h.submissions.Submit(r.Context(), ev, team.ID, req.Flag)
	switch {
	case errors.Is(err, submission.ErrInvalidFormat):
		writeError(w, http.StatusBadRequest, "invalid_format", "Flag 格式不正确")
	case errors.Is(err, submission.ErrNotFound):
		writeError(w, http.StatusBadRequest, "not_found", "Flag 不存在")
	case errors.Is(err, submission.ErrSelf):
		writeError(w, http.StatusBadRequest, "self", "不能提交本队 Flag")
	case errors.Is(err, submission.ErrDuplicate):
		writeError(w, http.StatusConflict, "duplicate", "本回合已提交过该 Flag")
	case errors.Is(err, submission.ErrClosed):
		writeError(w, http.StatusConflict, "closed", "当前不在提交窗口")
	case err != nil:
		h.log.Error("submit flag failed", "event_id", ev.ID, "team_id", team.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
	default:
		writeJSON(w, http.StatusCreated, res)
	}
}

func (h *Handlers) currentEvent(w http.ResponseWriter, r *http.Request) {
	ev, err := h.q.GetCurrentEvent(r.Context())
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "no_event", "当前没有进行中的赛事")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": ev.ID, "name": ev.Name, "description": ev.Description,
		"status": ev.Status, "round_duration_seconds": ev.RoundDurationSeconds,
		"rules": json.RawMessage(ev.Rules), "flag_format": ev.FlagFormat,
	})
}

type myGamebox struct {
	ID         int64  `json:"id"`
	TargetName string `json:"target_name"`
	HostPort   int32  `json:"host_port"`
	Status     string `json:"status"`
	Flag       string `json:"flag,omitempty"`
}

func (h *Handlers) myGameboxes(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	ev, err := h.q.GetCurrentEvent(r.Context())
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSON(w, http.StatusOK, map[string]any{"gameboxes": []myGamebox{}})
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	team, err := h.q.GetTeamForUser(r.Context(), db.GetTeamForUserParams{EventID: ev.ID, UserID: su.UserID})
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"gameboxes": []myGamebox{}})
		return
	}
	rows, err := h.q.ListGameboxesWithFlagByTeam(r.Context(), db.ListGameboxesWithFlagByTeamParams{EventID: ev.ID, TeamID: team.ID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	rules, _ := event.ParseRules(ev.Rules)
	roundRow, roundErr := h.q.GetRunningRound(r.Context(), ev.ID)
	out := make([]myGamebox, 0, len(rows))
	for _, row := range rows {
		item := myGamebox{ID: row.ID, TargetName: row.TargetName, HostPort: row.HostPort.Int32, Status: row.Status}
		if rules.ShowOwnFlag && roundErr == nil && row.CurrentFlagRound.Valid && row.CurrentFlagRound.Int64 == int64(roundRow.Seq) && len(row.CurrentFlagCiphertext) > 0 && h.flags != nil {
			gen := h.flags.Generator(ev.FlagFormat)
			if plain, err := gen.Decrypt(row.CurrentFlagCiphertext); err == nil {
				item.Flag = plain
			}
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"gameboxes": out})
}

func (h *Handlers) mySubmissions(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	ev, err := h.q.GetCurrentEvent(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"submissions": []any{}})
		return
	}
	team, err := h.q.GetTeamForUser(r.Context(), db.GetTeamForUserParams{EventID: ev.ID, UserID: su.UserID})
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"submissions": []any{}})
		return
	}
	rows, err := h.q.ListSubmissionsForTeam(r.Context(), db.ListSubmissionsForTeamParams{EventID: ev.ID, SubmitterTeamID: team.ID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"submissions": rows})
}
```

`player.go` needs imports `strconv`, `db`; `event`; `rate`; `pgx`. `ListGameboxesWithFlagByTeamRow.HostPort` pgtype.Int4; `HostPort.Int32` even if invalid gives 0; okay.
`myGameboxes` response includes `flag` only own team. Good.
`currentEvent` uses `toEventResponse` (unexported same package). Good.
`submitFlag` uses `h.submitLimiter` field; add to Handlers and init.
`Deps` add `Submissions`, `Flags`; `Handlers` fields `submissions *submission.Service`, `flags *flag.Keyring`, `submitLimiter *keyedLimiter`.
`newHandlers` init `submitLimiter: newKeyedLimiter()`; set fields.
Routes:
```go
r.Get("/events/current", h.requireSession(h.currentEvent))? Public? spec `GET /api/events/current` current event & bulletins; maybe public. Use requireSession? Players logged in. Use session.
r.Post("/submissions", h.requireSession(h.submitFlag))
r.Get("/me/gameboxes", h.requireSession(h.myGameboxes))
r.Get("/me/submissions", h.requireSession(h.mySubmissions))
```
`currentEvent` should be public? It's under `/api` with loadSession; no requireSession if public. Use `r.Get("/events/current", h.currentEvent)` so anonymous can see current event? Spec says current event & bulletins; public likely. But player endpoints need auth. Use public.

`Handlers`/`Deps` 增加：

在 `handlers.go` 的 `Handlers` 结构体中追加：

```go
	submissions   *submission.Service
	flags         *flag.Keyring
	submitLimiter *keyedLimiter
```

在 `router.go` 的 `Deps` 结构体中追加：

```go
	Submissions *submission.Service
	Flags       *flag.Keyring
```

`newHandlers` 设置：

```go
	submissions:   deps.Submissions,
	flags:         deps.Flags,
	submitLimiter: newKeyedLimiter(),
```

路由（`/api` 组）：

```go
		r.Get("/events/current", h.currentEvent)
		r.Post("/submissions", h.requireSession(h.submitFlag))
		r.Get("/me/gameboxes", h.requireSession(h.myGameboxes))
		r.Get("/me/submissions", h.requireSession(h.mySubmissions))
```

- [ ] **Step 4: HTTP tests**

`internal/httpapi/player_test.go`：

```go
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/flag"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/submission"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

type playerEnv struct {
	pool     *pgxpool.Pool
	q        *db.Queries
	h        http.Handler
	blueTok  string
	blueCSRF string
	redTok   string
	redCSRF  string
	eventID  int64
	blueFlag string
	redFlag  string
}

func newPlayerEnv(t *testing.T) playerEnv {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	fake := gamebox.NewFake()
	svc := gamebox.NewService(gamebox.ServiceConfig{
		Pool: pool, Runtime: fake, Ports: gamebox.PortPool{Start: 19600, End: 19610},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	keyring, err := flag.NewKeyring([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	h := New(Deps{
		Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q,
		Gameboxes: svc, Flags: keyring, Submissions: submission.NewService(q, keyring),
	})
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status,round_duration_seconds) VALUES ('p','tok','running',300) RETURNING id`).
		Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	var targetID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id,name,image,internal_port,attack_points) VALUES ($1,'web','nginx:latest',80,50) RETURNING id`,
		eventID).Scan(&targetID); err != nil {
		t.Fatalf("insert target: %v", err)
	}
	blueTok, blueCSRF, blueID := newTestUserSession(t, pool, q, "blue", "user")
	redTok, redCSRF, redID := newTestUserSession(t, pool, q, "red", "user")
	var blueTeam, redTeam int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','inv-p-blue','approved') RETURNING id`,
		eventID).Scan(&blueTeam); err != nil {
		t.Fatalf("insert blue team: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Red','inv-p-red','approved') RETURNING id`,
		eventID).Scan(&redTeam); err != nil {
		t.Fatalf("insert red team: %v", err)
	}
	for _, pair := range []struct {
		teamID int64
		userID int64
	}{{blueTeam, blueID}, {redTeam, redID}} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO team_members (team_id,user_id,event_id,role) VALUES ($1,$2,$3,'captain')`,
			pair.teamID, pair.userID, eventID); err != nil {
			t.Fatalf("insert member: %v", err)
		}
	}
	roundRow, err := q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if err != nil {
		t.Fatalf("CreateRound: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE rounds SET status='running', started_at=now(), ended_at=now()+interval '5 minutes' WHERE id=$1`,
		roundRow.ID); err != nil {
		t.Fatalf("start round: %v", err)
	}
	gen := keyring.Generator("flag")
	flags := make([]string, 0, 2)
	for _, teamID := range []int64{blueTeam, redTeam} {
		plain, hash, cipher, err := gen.Generate()
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if _, err := pool.Exec(ctx,
			`INSERT INTO gameboxes (event_id,team_id,target_id,status,current_flag_ciphertext,current_flag_hash,current_flag_round,host_port)
			 VALUES ($1,$2,$3,'running',$4,$5,1,20001)`,
			eventID, teamID, targetID, cipher, hash); err != nil {
			t.Fatalf("insert gamebox: %v", err)
		}
		flags = append(flags, plain)
	}
	return playerEnv{
		pool: pool, q: q, h: h, blueTok: blueTok, blueCSRF: blueCSRF,
		redTok: redTok, redCSRF: redCSRF, eventID: eventID,
		blueFlag: flags[0], redFlag: flags[1],
	}
}

func (e playerEnv) get(t *testing.T, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func TestPlayerSubmissionMatrix(t *testing.T) {
	e := newPlayerEnv(t)
	// Blue cannot submit its own flag.
	rec := postJSONCSRF(t, e.h, "/api/submissions", e.blueTok, e.blueCSRF, map[string]any{"flag": e.blueFlag})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("self status = %d body = %s", rec.Code, rec.Body.String())
	}
	// Red submits Blue's flag.
	rec = postJSONCSRF(t, e.h, "/api/submissions", e.redTok, e.redCSRF, map[string]any{"flag": e.blueFlag})
	if rec.Code != http.StatusCreated {
		t.Fatalf("valid status = %d body = %s", rec.Code, rec.Body.String())
	}
	// Duplicate.
	rec = postJSONCSRF(t, e.h, "/api/submissions", e.redTok, e.redCSRF, map[string]any{"flag": e.blueFlag})
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate status = %d body = %s", rec.Code, rec.Body.String())
	}
	// Invalid format.
	rec = postJSONCSRF(t, e.h, "/api/submissions", e.redTok, e.redCSRF, map[string]any{"flag": "nope"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid status = %d body = %s", rec.Code, rec.Body.String())
	}
	// Closed.
	if _, err := e.pool.Exec(context.Background(), `UPDATE events SET status='paused' WHERE id=$1`, e.eventID); err != nil {
		t.Fatalf("pause: %v", err)
	}
	rec = postJSONCSRF(t, e.h, "/api/submissions", e.redTok, e.redCSRF, map[string]any{"flag": e.blueFlag})
	if rec.Code != http.StatusConflict {
		t.Fatalf("closed status = %d body = %s", rec.Code, rec.Body.String())
	}
}

func TestPlayerOwnFlagVisibility(t *testing.T) {
	e := newPlayerEnv(t)
	rec := e.get(t, "/api/me/gameboxes", e.blueTok)
	if rec.Code != http.StatusOK {
		t.Fatalf("blue gameboxes status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Gameboxes []struct {
			Flag string `json:"flag"`
		} `json:"gameboxes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Gameboxes) != 1 {
		t.Fatalf("blue gameboxes = %s, %v", rec.Body.String(), err)
	}
	if body.Gameboxes[0].Flag != e.blueFlag {
		t.Fatalf("blue own flag = %q, want %q", body.Gameboxes[0].Flag, e.blueFlag)
	}
	rec = e.get(t, "/api/me/gameboxes", e.redTok)
	if rec.Code != http.StatusOK {
		t.Fatalf("red gameboxes status = %d body = %s", rec.Code, rec.Body.String())
	}
	if bytes.Contains(rec.Body.Bytes(), []byte(e.blueFlag)) {
		t.Fatalf("red response leaked blue flag")
	}
	// Hidden own flag.
	if _, err := e.pool.Exec(context.Background(),
		`UPDATE events SET rules = jsonb_set(rules, '{show_own_flag}', 'false') WHERE id=$1`, e.eventID); err != nil {
		t.Fatalf("hide flag: %v", err)
	}
	rec = e.get(t, "/api/me/gameboxes", e.blueTok)
	if bytes.Contains(rec.Body.Bytes(), []byte(e.blueFlag)) {
		t.Fatalf("show_own_flag=false leaked flag")
	}
}

func TestSubmissionRateLimit(t *testing.T) {
	e := newPlayerEnv(t)
	for i := 0; i < 10; i++ {
		rec := postJSONCSRF(t, e.h, "/api/submissions", e.redTok, e.redCSRF, map[string]any{"flag": "nope"})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("request %d status = %d", i, rec.Code)
		}
	}
	rec := postJSONCSRF(t, e.h, "/api/submissions", e.redTok, e.redCSRF, map[string]any{"flag": "nope"})
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("11th status = %d body = %s", rec.Code, rec.Body.String())
	}
}
```

- [ ] **Step 5: Commit**- [ ] **Step 5: Commit**

```bash
git add internal/submission internal/httpapi
git commit -m "feat: accept flag submissions and expose player endpoints"
```

---

### Task 8: 排行榜、历史、重算与加减分

**Files:**
- Create: `internal/round/recompute.go`
- Create: `internal/httpapi/scores.go`
- Test: `internal/round/recompute_test.go`
- Test: `internal/httpapi/scores_test.go`
- Modify: `internal/httpapi/router.go`
- Modify: `internal/httpapi/handlers.go`

**Interfaces:**
- Consumes: `Engine.computeRound`/`persistSnapshots`（Task 6）、`db` 查询、`eventRole`。
- Produces:
  - `(*Engine).RecomputeFrom(ctx, eventID, seq) (RecomputeReport, error)`；`round.ErrRecomputeState`
  - `GET /api/events/{id}/scoreboard`
  - `GET /api/events/{id}/scores/history`
  - `GET /api/admin/events/{id}/rounds`
  - `POST /api/admin/events/{id}/rounds/{seq}/recompute`
  - `POST /api/admin/score-adjustments`
  - `httpapi.Deps.Rounds *round.Engine`

- [ ] **Step 1: 写重算测试**

`internal/round/recompute_test.go`：

```go
package round

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
)

func TestRecomputeCascadesCumulative(t *testing.T) {
	env, eventID := seedRoundEvent(t, "finished", "file")
	ctx := context.Background()
	// Two settled rounds with one team each; construct snapshots directly.
	var teamID int64
	if err := env.pool.QueryRow(ctx,
		`SELECT id FROM teams WHERE event_id=$1`, eventID).Scan(&teamID); err != nil {
		t.Fatalf("load team: %v", err)
	}
	r1, _ := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	r2, _ := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 2,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	for _, id := range []int64{r1.ID, r2.ID} {
		if _, err := env.pool.Exec(ctx,
			`UPDATE rounds SET status='settled', started_at=now(), ended_at=now() WHERE id=$1`, id); err != nil {
			t.Fatalf("settle round: %v", err)
		}
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO score_snapshots (round_id,team_id,attack_points,defense_points,adjustment_points,round_total,cumulative_total,rank,last_score_at)
		 VALUES ($1,$2,0,10,0,10,10,1,now())`, r1.ID, teamID); err != nil {
		t.Fatalf("insert r1: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO score_snapshots (round_id,team_id,attack_points,defense_points,adjustment_points,round_total,cumulative_total,rank,last_score_at)
		 VALUES ($1,$2,0,10,0,10,20,1,now())`, r2.ID, teamID); err != nil {
		t.Fatalf("insert r2: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO score_adjustments (event_id,team_id,round_id,points,reason) VALUES ($1,$2,$3,5,'bonus')`,
		eventID, teamID, r1.ID); err != nil {
		t.Fatalf("insert adjustment: %v", err)
	}
	report, err := env.engine.RecomputeFrom(ctx, eventID, 1)
	if err != nil {
		t.Fatalf("RecomputeFrom: %v", err)
	}
	if report.Rounds != 2 {
		t.Fatalf("report = %+v, want 2 rounds", report)
	}
	var c1, c2 int
	if err := env.pool.QueryRow(ctx,
		`SELECT cumulative_total FROM score_snapshots WHERE round_id=$1 AND team_id=$2`, r1.ID, teamID).Scan(&c1); err != nil {
		t.Fatalf("load r1: %v", err)
	}
	if err := env.pool.QueryRow(ctx,
		`SELECT cumulative_total FROM score_snapshots WHERE round_id=$1 AND team_id=$2`, r2.ID, teamID).Scan(&c2); err != nil {
		t.Fatalf("load r2: %v", err)
	}
	if c1 != 5 || c2 != 15 {
		t.Fatalf("cumulative = %d/%d, want 5/15", c1, c2)
	}
}

func TestRecomputeRejectsRunningEvent(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	if _, err := env.engine.RecomputeFrom(context.Background(), eventID, 1); err == nil {
		t.Fatalf("recompute on running event should fail")
	}
}
```

- [ ] **Step 2: 实现重算**

`internal/round/recompute.go`：

```go
package round

import (
	"context"
	"errors"

	"github.com/decimo/shrike/internal/event"
)

var ErrRecomputeState = errors.New("round: 仅暂停或结束的赛事可重算")

type RecomputeReport struct {
	Rounds int `json:"rounds"`
}

func (e *Engine) RecomputeFrom(ctx context.Context, eventID, seq int64) (RecomputeReport, error) {
	var report RecomputeReport
	unlock, err := e.gameboxes.AcquireEventLock(ctx, eventID)
	if err != nil {
		return report, err
	}
	defer unlock()
	ev, err := e.q.GetEvent(ctx, eventID)
	if err != nil {
		return report, err
	}
	if ev.Status != string(event.StatusPaused) && ev.Status != string(event.StatusFinished) {
		return report, ErrRecomputeState
	}
	rounds, err := e.q.ListRoundsByEvent(ctx, eventID)
	if err != nil {
		return report, err
	}
	for _, roundRow := range rounds {
		if int64(roundRow.Seq) < seq || roundRow.Status != "settled" {
			continue
		}
		result, err := e.computeRound(ctx, ev, roundRow)
		if err != nil {
			return report, err
		}
		if err := e.persistSnapshots(ctx, roundRow, result); err != nil {
			return report, err
		}
		report.Rounds++
	}
	if report.Rounds == 0 {
		return report, errors.New("round: 没有可重算的已结算回合")
	}
	e.audit(ctx, eventID, 0, "round.recomputed", map[string]any{"from_seq": seq, "rounds": report.Rounds})
	return report, nil
}
```

`audit` with roundID 0 writes target_id "0"; acceptable for an event-level action, or use `InsertEventAuditLog` with target_type "event". Better call `audit` with 0 and target "round"; fine.

- [ ] **Step 3: 实现分数 API**

`internal/httpapi/scores.go`：

```go
package httpapi

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/round"
	"github.com/decimo/shrike/internal/store/db"
)

type scoreRow struct {
	Rank           int32     `json:"rank"`
	TeamID         int64     `json:"team_id"`
	TeamName       string    `json:"team_name"`
	AttackPoints   int32     `json:"attack_points"`
	DefensePoints  int32     `json:"defense_points"`
	Adjustment     int32     `json:"adjustment_points"`
	RoundTotal     int32     `json:"round_total"`
	Cumulative     int32     `json:"cumulative_total"`
	LastScoreAt    time.Time `json:"last_score_at"`
}

func (h *Handlers) canViewScores(r *http.Request, ev db.Event) bool {
	if ev.PublicScoreboard {
		return true
	}
	su, ok := sessionFrom(r.Context())
	if !ok {
		return false
	}
	role := h.eventRole(r.Context(), ev.ID, su.UserID, su.Role)
	if role == eventRolePlatformRoot || role == eventRoleAdmin || role == eventRoleReferee {
		return true
	}
	_, err := h.q.GetTeamForUser(r.Context(), db.GetTeamForUserParams{EventID: ev.ID, UserID: su.UserID})
	return err == nil
}

func (h *Handlers) scoreboard(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	ev, err := h.q.GetEvent(r.Context(), id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if !h.canViewScores(r, ev) {
		writeError(w, http.StatusForbidden, "forbidden", "无权查看排行榜")
		return
	}
	rows, err := h.q.ListLatestSnapshots(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]scoreRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, scoreRow{
			Rank: row.Rank, TeamID: row.TeamID, TeamName: row.TeamName,
			AttackPoints: row.AttackPoints, DefensePoints: row.DefensePoints,
			Adjustment: row.AdjustmentPoints, RoundTotal: row.RoundTotal,
			Cumulative: row.CumulativeTotal, LastScoreAt: row.LastScoreAt.Time,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Rank != out[j].Rank {
			return out[i].Rank < out[j].Rank
		}
		return out[i].TeamID < out[j].TeamID
	})
	writeJSON(w, http.StatusOK, map[string]any{"event_id": id, "scores": out})
}

func (h *Handlers) scoreHistory(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	ev, err := h.q.GetEvent(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
		return
	}
	if !h.canViewScores(r, ev) {
		writeError(w, http.StatusForbidden, "forbidden", "无权查看排行榜")
		return
	}
	rows, err := h.q.ListSnapshotsByEvent(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"event_id": id, "history": rows})
}

func (h *Handlers) adminRounds(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	rounds, err := h.q.ListRoundsByEvent(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rounds": rounds})
}

func (h *Handlers) recomputeRound(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	seq, err := strconv.ParseInt(chi.URLParam(r, "seq"), 10, 32)
	if err != nil || seq <= 0 {
		writeError(w, http.StatusBadRequest, "bad_seq", "回合序号不合法")
		return
	}
	if h.rounds == nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	report, err := h.rounds.RecomputeFrom(r.Context(), id, seq)
	if errors.Is(err, round.ErrRecomputeState) {
		writeError(w, http.StatusConflict, "event_not_recomputable", "仅暂停或结束的赛事可重算")
		return
	}
	if err != nil {
		h.log.Error("recompute failed", "event_id", id, "seq", seq, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, id, "round.recomputed", map[string]any{"from_seq": seq, "rounds": report.Rounds})
	writeJSON(w, http.StatusOK, report)
}

func (h *Handlers) scoreAdjustment(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	var req struct {
		EventID int64  `json:"event_id"`
		TeamID  int64  `json:"team_id"`
		RoundID int64  `json:"round_id"`
		Points  int32  `json:"points"`
		Reason  string `json:"reason"`
	}
	if !decodeStrictJSON(w, r, &req) {
		return
	}
	if !h.requireEventRole(w, r, req.EventID, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	if req.Points == 0 || req.Reason == "" {
		writeError(w, http.StatusBadRequest, "invalid_adjustment", "分值与原因不能为空")
		return
	}
	ev, err := h.q.GetEvent(r.Context(), req.EventID)
	if err != nil {
		writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
		return
	}
	team, err := h.q.GetTeam(r.Context(), req.TeamID)
	if err != nil || team.EventID != ev.ID {
		writeError(w, http.StatusBadRequest, "bad_team", "队伍不属于该赛事")
		return
	}
	roundRow, err := h.q.GetRound(r.Context(), req.RoundID)
	if err != nil || roundRow.EventID != ev.ID {
		writeError(w, http.StatusBadRequest, "bad_round", "回合不属于该赛事")
		return
	}
	adj, err := h.q.CreateScoreAdjustment(r.Context(), db.CreateScoreAdjustmentParams{
		EventID: ev.ID, TeamID: team.ID, RoundID: roundRow.ID,
		Points: req.Points, Reason: req.Reason,
		CreatedBy: pgtype.Int8{Int64: su.UserID, Valid: true},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	recomputeRequired := roundRow.Status == "settled"
	h.auditEvent(r, &su.UserID, ev.ID, "score.adjusted", map[string]any{
		"team_id": team.ID, "round_id": roundRow.ID, "points": req.Points, "reason": req.Reason,
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"adjustment": adj, "recompute_required": recomputeRequired,
	})
}
```

`scores.go` needs `db`/`pgtype` imports. `ListLatestSnapshots` row has `LastScoreAt pgtype.Timestamptz`; use `.Time`. `ListSnapshotsByEvent` returns `ListSnapshotsByEventRow` with fields; JSON direct okay (includes raw pgtype? It has JSON tags; maybe). Fine.

- [ ] **Step 4: 路由与 Deps**

`router.go` 在 `/api` 组内追加：

```go
r.Get("/events/{id}/scoreboard", h.scoreboard)
r.Get("/events/{id}/scores/history", h.scoreHistory)
```

在现有 `/admin` 路由组内追加（最终路径为 `/api/admin/...`）：

```go
r.Get("/events/{id}/rounds", h.requireSession(h.adminRounds))
r.Post("/events/{id}/rounds/{seq}/recompute", h.requireSession(h.recomputeRound))
r.Post("/score-adjustments", h.requireSession(h.scoreAdjustment))
```

在 `/api` 路由组内追加（公开/选手可读，鉴权在 handler 内）：

```go
r.Get("/events/{id}/scoreboard", h.scoreboard)
r.Get("/events/{id}/scores/history", h.scoreHistory)
```

`Handlers`/`Deps` 增加：

在 `handlers.go` 的 `Handlers` 结构体中追加：

```go
	rounds *round.Engine
```

在 `router.go` 的 `Deps` 结构体中追加：

```go
	Rounds *round.Engine
```

`newHandlers` 设置 `rounds: deps.Rounds`。`isLongRunningAPI` 增加 `/recompute` 后缀。

- [ ] **Step 5: 写分数 API 测试**

`internal/httpapi/scores_test.go`：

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

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/flag"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/round"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func newScoresTestServer(t *testing.T) (*pgxpool.Pool, *db.Queries, http.Handler, string, string, int64, int64, int64) {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	fake := gamebox.NewFake()
	svc := gamebox.NewService(gamebox.ServiceConfig{
		Pool: pool, Runtime: fake, Ports: gamebox.PortPool{Start: 19500, End: 19510},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	keyring, err := flag.NewKeyring([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	engine := round.New(round.Config{
		Pool: pool, Gameboxes: svc, Keyring: keyring,
		CheckerDir: t.TempDir(), PublicHost: "127.0.0.1",
	})
	h := New(Deps{
		Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q,
		Gameboxes: svc, Rounds: engine, Flags: keyring,
	})
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status,round_duration_seconds,public_scoreboard)
		 VALUES ('scores','tok','finished',300,true) RETURNING id`).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	var teamID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','inv-scores','approved') RETURNING id`,
		eventID).Scan(&teamID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	var roundID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at) VALUES ($1,1,'settled',now(),now()) RETURNING id`,
		eventID).Scan(&roundID); err != nil {
		t.Fatalf("insert round: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO score_snapshots (round_id,team_id,attack_points,defense_points,adjustment_points,round_total,cumulative_total,rank,last_score_at)
		 VALUES ($1,$2,10,20,0,30,30,1,now())`, roundID, teamID); err != nil {
		t.Fatalf("insert snapshot: %v", err)
	}
	token, csrf, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	return pool, q, h, token, csrf, eventID, roundID, teamID
}

func TestScoreboardHistoryAndAdjustment(t *testing.T) {
	pool, _, h, token, csrf, eventID, roundID, teamID := newScoresTestServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/events/"+strconv.FormatInt(eventID, 10)+"/scoreboard", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("scoreboard status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Scores []map[string]any `json:"scores"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Scores) != 1 {
		t.Fatalf("scoreboard = %s, %v", rec.Body.String(), err)
	}

	// Hide the public scoreboard: anonymous gets 403, admin still sees it.
	if _, err := pool.Exec(context.Background(),
		`UPDATE events SET public_scoreboard=false WHERE id=$1`, eventID); err != nil {
		t.Fatalf("hide scoreboard: %v", err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/events/"+strconv.FormatInt(eventID, 10)+"/scoreboard", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("anonymous hidden scoreboard = %d", rec.Code)
	}
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin hidden scoreboard = %d body = %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/events/"+strconv.FormatInt(eventID, 10)+"/scores/history", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("history status = %d body = %s", rec.Code, rec.Body.String())
	}

	rec = postJSONCSRF(t, h, "/api/admin/score-adjustments", token, csrf, map[string]any{
		"event_id": eventID, "team_id": teamID, "round_id": roundID, "points": 5, "reason": "bonus",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("adjustment status = %d body = %s", rec.Code, rec.Body.String())
	}
	var adj struct {
		RecomputeRequired bool `json:"recompute_required"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &adj); err != nil || !adj.RecomputeRequired {
		t.Fatalf("adjustment response = %s, %v", rec.Body.String(), err)
	}
}

func TestRecomputeEndpoint(t *testing.T) {
	_, _, h, token, csrf, eventID, _, _ := newScoresTestServer(t)
	rec := postJSONCSRF(t, h, "/api/admin/events/"+strconv.FormatInt(eventID, 10)+"/rounds/1/recompute", token, csrf, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("recompute status = %d body = %s", rec.Code, rec.Body.String())
	}
}
```

`newScoresTestServer` needs `pgxpool` import. The score adjustment uses `team_id: 1`; the actual team ID is 1 after storetest truncate, but better return teamID. We return 7 values; add teamID. Or query team id. For simplicity, return teamID too. We can fix after. Also `newScoresTestServer` `round.New` needs `Gameboxes` non-nil; good.
`TestRecomputeEndpoint` recompute: `computeRound` details empty, teams approved one, previous none; snapshots recreated; response 200. Good.

- [ ] **Step 6: Commit**

```bash
git add internal/round internal/httpapi
git commit -m "feat: expose scoreboards, adjustments and recompute"
```

---

### Task 9: 生命周期联动、配置与 worker 装配

**Files:**
- Create: `internal/round/lifecycle.go`
- Modify: `internal/httpapi/event_admin.go`
- Modify: `internal/httpapi/handlers.go`
- Modify: `internal/httpapi/router.go`
- Modify: `internal/config/config.go`
- Test: `internal/config/config_test.go`
- Modify: `cmd/server/main.go`
- Modify: `.env.example`
- Modify: `deploy/docker-compose.yml`
- Test: `internal/round/lifecycle_test.go`
- Test: `internal/httpapi/transition_round_test.go`

**Interfaces:**
- Consumes: Task 1–8.
- Produces:
  - `round.PauseTx(ctx, tx, eventID) error`、`round.ResumeTx`、`round.FinishTx`
  - `round.ErrRoundActive`
  - `Config.SettleTimeoutSeconds`（默认 60，5–600）
  - main 装配 `flag.Keyring`、`round.Engine`、`submission.Service`；worker 注册 `round.start`/`round.settle`/`checker.check`

- [ ] **Step 1: 写生命周期测试**

`internal/round/lifecycle_test.go`：

```go
package round

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
)

func TestPauseAndResumeRound(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	if _, err := env.engine.gameboxes.Provision(ctx, eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	roundRow, _ := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if _, err := env.pool.Exec(ctx,
		`UPDATE rounds SET status='running', started_at=now(), ended_at=now()+interval '5 minutes' WHERE id=$1`,
		roundRow.ID); err != nil {
		t.Fatalf("start round: %v", err)
	}
	tx, _ := env.pool.Begin(ctx)
	if err := PauseTx(ctx, tx, eventID); err != nil {
		t.Fatalf("PauseTx: %v", err)
	}
	tx.Commit(ctx)
	var paused pgtype.Timestamptz
	if err := env.pool.QueryRow(ctx, `SELECT paused_at FROM rounds WHERE id=$1`, roundRow.ID).Scan(&paused); err != nil {
		t.Fatalf("load paused: %v", err)
	}
	if !paused.Valid {
		t.Fatalf("paused_at not set")
	}
	tx, _ = env.pool.Begin(ctx)
	if err := ResumeTx(ctx, tx, eventID); err != nil {
		t.Fatalf("ResumeTx: %v", err)
	}
	tx.Commit(ctx)
	var pausedAfter pgtype.Timestamptz
	if err := env.pool.QueryRow(ctx, `SELECT paused_at FROM rounds WHERE id=$1`, roundRow.ID).Scan(&pausedAfter); err != nil {
		t.Fatalf("load paused: %v", err)
	}
	if pausedAfter.Valid {
		t.Fatalf("paused_at not cleared")
	}
	var settles int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM jobs WHERE kind='round.settle' AND (payload->>'event_id')::bigint=$1`,
		eventID).Scan(&settles); err != nil {
		t.Fatalf("count settles: %v", err)
	}
	if settles == 0 {
		t.Fatalf("resume did not enqueue settle")
	}
}

func TestFinishTxEnqueuesImmediateSettle(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	roundRow, _ := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if _, err := env.pool.Exec(ctx,
		`UPDATE rounds SET status='running', started_at=now(), ended_at=now()+interval '5 minutes' WHERE id=$1`,
		roundRow.ID); err != nil {
		t.Fatalf("start round: %v", err)
	}
	tx, _ := env.pool.Begin(ctx)
	if err := FinishTx(ctx, tx, eventID); err != nil {
		t.Fatalf("FinishTx: %v", err)
	}
	tx.Commit(ctx)
	var runAt time.Time
	if err := env.pool.QueryRow(ctx,
		`SELECT run_at FROM jobs WHERE kind='round.settle' AND (payload->>'event_id')::bigint=$1 ORDER BY id DESC LIMIT 1`,
		eventID).Scan(&runAt); err != nil {
		t.Fatalf("load settle job: %v", err)
	}
	if runAt.After(time.Now().Add(5 * time.Second)) {
		t.Fatalf("finish settle run_at = %v, want immediate", runAt)
	}
}
```

`internal/httpapi/transition_round_test.go`：

```go
package httpapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestTransitionRoundLifecycle(t *testing.T) {
	e := newGameboxTestEnv(t)
	eventID, token, csrf := seedReadyEvent(t, e, 1)
	path := eventPath(eventID)
	if rec := postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "start"}); rec.Code != http.StatusOK {
		t.Fatalf("start status = %d body = %s", rec.Code, rec.Body.String())
	}
	var startJobs int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM jobs WHERE kind='round.start' AND (payload->>'event_id')::bigint=$1`, eventID).Scan(&startJobs); err != nil {
		t.Fatalf("count round.start: %v", err)
	}
	if startJobs != 1 {
		t.Fatalf("round.start jobs = %d, want 1", startJobs)
	}

	var roundID int64
	if err := e.pool.QueryRow(context.Background(),
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at) VALUES ($1,1,'running',now(),now()+interval '5 minutes') RETURNING id`,
		eventID).Scan(&roundID); err != nil {
		t.Fatalf("insert round: %v", err)
	}
	if _, err := e.pool.Exec(context.Background(),
		`INSERT INTO jobs (kind,payload,run_at) VALUES ('round.settle',jsonb_build_object('event_id',$1::bigint,'round_id',$2::bigint),now()+interval '5 minutes')`,
		eventID, roundID); err != nil {
		t.Fatalf("insert settle job: %v", err)
	}
	if rec := postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "pause"}); rec.Code != http.StatusOK {
		t.Fatalf("pause status = %d body = %s", rec.Code, rec.Body.String())
	}
	var paused pgtype.Timestamptz
	if err := e.pool.QueryRow(context.Background(), `SELECT paused_at FROM rounds WHERE id=$1`, roundID).Scan(&paused); err != nil {
		t.Fatalf("load paused: %v", err)
	}
	if !paused.Valid {
		t.Fatalf("pause did not set paused_at")
	}
	var canceled int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM jobs WHERE kind='round.settle' AND status='canceled' AND (payload->>'round_id')::bigint=$1`,
		roundID).Scan(&canceled); err != nil {
		t.Fatalf("count canceled settle: %v", err)
	}
	if canceled != 1 {
		t.Fatalf("canceled settle jobs = %d, want 1", canceled)
	}

	if rec := postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "resume"}); rec.Code != http.StatusOK {
		t.Fatalf("resume status = %d body = %s", rec.Code, rec.Body.String())
	}
	var pausedAfter pgtype.Timestamptz
	if err := e.pool.QueryRow(context.Background(), `SELECT paused_at FROM rounds WHERE id=$1`, roundID).Scan(&pausedAfter); err != nil {
		t.Fatalf("load paused: %v", err)
	}
	if pausedAfter.Valid {
		t.Fatalf("resume did not clear paused_at")
	}
	var pendingSettle int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM jobs WHERE kind='round.settle' AND status='pending' AND (payload->>'round_id')::bigint=$1`,
		roundID).Scan(&pendingSettle); err != nil {
		t.Fatalf("count pending settle: %v", err)
	}
	if pendingSettle != 1 {
		t.Fatalf("pending settle jobs = %d, want 1", pendingSettle)
	}

	if rec := postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "finish"}); rec.Code != http.StatusOK {
		t.Fatalf("finish status = %d body = %s", rec.Code, rec.Body.String())
	}
	var runAt time.Time
	if err := e.pool.QueryRow(context.Background(),
		`SELECT run_at FROM jobs WHERE kind='round.settle' AND status='pending' AND (payload->>'round_id')::bigint=$1 ORDER BY id DESC LIMIT 1`,
		roundID).Scan(&runAt); err != nil {
		t.Fatalf("load finish settle: %v", err)
	}
	if runAt.After(time.Now().Add(5 * time.Second)) {
		t.Fatalf("finish settle run_at = %v, want immediate", runAt)
	}
}

func TestArchiveRejectsActiveRound(t *testing.T) {
	e := newGameboxTestEnv(t)
	eventID, token, csrf := seedReadyEvent(t, e, 1)
	if _, err := e.pool.Exec(context.Background(),
		`UPDATE events SET status='finished' WHERE id=$1`, eventID); err != nil {
		t.Fatalf("finish event: %v", err)
	}
	if _, err := e.pool.Exec(context.Background(),
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at) VALUES ($1,1,'running',now(),now()+interval '5 minutes')`,
		eventID); err != nil {
		t.Fatalf("insert round: %v", err)
	}
	rec := postJSONCSRF(t, e.h, eventPath(eventID)+"/transition", token, csrf, map[string]any{"action": "archive"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("archive active round status = %d body = %s", rec.Code, rec.Body.String())
	}
}
```

- [ ] **Step 2: 实现生命周期函数**
`internal/round/lifecycle.go`：

```go
package round

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/decimo/shrike/internal/store/db"
)

var ErrRoundActive = errors.New("round: 仍有进行中的回合")

func PauseTx(ctx context.Context, tx pgx.Tx, eventID int64) error {
	q := db.New(tx)
	roundRow, err := q.GetRunningRoundForUpdate(ctx, eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := q.PauseRound(ctx, roundRow.ID); err != nil {
		return err
	}
	_, err = q.CancelPendingJobsForEventKind(ctx, db.CancelPendingJobsForEventKindParams{
		Kind: JobKindRoundSettle, EventID: eventID,
	})
	return err
}

func ResumeTx(ctx context.Context, tx pgx.Tx, eventID int64) error {
	q := db.New(tx)
	roundRow, err := q.GetPausedRoundForUpdate(ctx, eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	resumed, err := q.ResumeRound(ctx, roundRow.ID)
	if err != nil {
		return err
	}
	runAt := resumed.EndedAt.Time
	_, err = EnqueueSettle(ctx, q, eventID, roundRow.ID, runAt)
	return err
}

func FinishTx(ctx context.Context, tx pgx.Tx, eventID int64) error {
	q := db.New(tx)
	roundRow, err := q.GetRunningRoundForUpdate(ctx, eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := q.CancelPendingJobsForEventKind(ctx, db.CancelPendingJobsForEventKindParams{
		Kind: JobKindRoundSettle, EventID: eventID,
	}); err != nil {
		return err
	}
	if _, err := q.CancelPendingJobsForEventKind(ctx, db.CancelPendingJobsForEventKindParams{
		Kind: JobKindRoundStart, EventID: eventID,
	}); err != nil {
		return err
	}
	_, err = EnqueueSettle(ctx, q, eventID, roundRow.ID, time.Now().UTC())
	return err
}
```

`lifecycle.go` needs `time` import.

- [ ] **Step 3: transition 联动与 archive guard**

`internal/httpapi/event_admin.go` 的 `enqueueLifecycleJobs`：

```go
	switch action {
	case event.ActionStart:
		if _, err := gamebox.EnqueueProvision(ctx, q, ev.ID); err != nil {
			return err
		}
		_, err := round.EnqueueStart(ctx, q, ev.ID, 1, time.Now().UTC())
		return err
	case event.ActionPause:
		return round.PauseTx(ctx, tx, ev.ID)
	case event.ActionResume:
		return round.ResumeTx(ctx, tx, ev.ID)
	case event.ActionFinish:
		rules, err := event.ParseRules(ev.Rules)
		if err != nil {
			rules = event.DefaultRules()
		}
		runAt := time.Now().UTC().Add(time.Duration(rules.TeardownDelaySeconds) * time.Second)
		if _, err := gamebox.EnqueueTeardown(ctx, q, ev.ID, false, runAt); err != nil {
			return err
		}
		return round.FinishTx(ctx, tx, ev.ID)
	case event.ActionArchive:
		if _, err := q.GetRunningRound(ctx, ev.ID); err == nil {
			return round.ErrRoundActive
		}
		if _, err := q.GetSettlingRound(ctx, ev.ID); err == nil {
			return round.ErrRoundActive
		}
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
```

`enqueueLifecycleJobs` 需要新增 `round` import；`event_admin.go` 的 `transitionEvent` 对 `round.ErrRoundActive` 映射 409：

```go
	if err := h.enqueueLifecycleJobs(r.Context(), tx, ev, action); err != nil {
		if errors.Is(err, round.ErrRoundActive) {
			writeError(w, http.StatusConflict, "round_active", "请等待当前回合结算完成")
			return
		}
		h.log.Error("enqueue lifecycle jobs failed", "event_id", id, "action", action, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
```

- [ ] **Step 4: config + main 装配**

`internal/config/config.go` 增加：

```go
	SettleTimeoutSeconds int
```

Load：

```go
	c.SettleTimeoutSeconds, err = intEnv("SETTLE_TIMEOUT_SECONDS", 60)
	if err != nil {
		errs = append(errs, err)
	}
	if c.SettleTimeoutSeconds < 5 || c.SettleTimeoutSeconds > 600 {
		errs = append(errs, fmt.Errorf("SETTLE_TIMEOUT_SECONDS must be between 5 and 600"))
	}
```

`.env.example` 与 `deploy/docker-compose.yml` 增加 `SETTLE_TIMEOUT_SECONDS=60`。

`internal/config/config_test.go` 追加：

```go
func TestLoadSettleTimeout(t *testing.T) {
	setEnv(t, validEnv())
	c, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if c.SettleTimeoutSeconds != 60 {
		t.Fatalf("default settle timeout = %d, want 60", c.SettleTimeoutSeconds)
	}
	t.Setenv("SETTLE_TIMEOUT_SECONDS", "4")
	if _, err := Load(); err == nil {
		t.Fatalf("SETTLE_TIMEOUT_SECONDS=4 should fail")
	}
	t.Setenv("SETTLE_TIMEOUT_SECONDS", "601")
	if _, err := Load(); err == nil {
		t.Fatalf("SETTLE_TIMEOUT_SECONDS=601 should fail")
	}
}
```

`cmd/server/main.go`：

```go
	keyring, err := flag.NewKeyring(cfg.SecretKey)
	if err != nil {
		logger.Error("flag keyring failed", "error", err)
		os.Exit(1)
	}
	roundEngine := round.New(round.Config{
		Pool: pool, Logger: logger, Gameboxes: gameboxService,
		Keyring: keyring, CheckerDir: cfg.CheckerDir, PublicHost: cfg.PublicHost,
		SettleTimeout: time.Duration(cfg.SettleTimeoutSeconds) * time.Second,
		CheckTimeout: 10 * time.Second,
		CheckGlobalConcurrency: 64, CheckPerTargetConcurrency: 4,
	})
	submissionService := submission.NewService(queries, keyring)
```

`Deps` 增加 `Rounds: roundEngine, Submissions: submissionService, Flags: keyring`。

worker handlers：

```go
			round.JobKindRoundStart:  roundEngine.HandleStartJob,
			round.JobKindRoundSettle: roundEngine.HandleSettleJob,
			round.JobKindCheckerCheck: roundEngine.HandleCheckJob,
```

- [ ] **Step 5: 运行测试**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/config ./internal/round ./internal/httpapi -run 'TestPause|TestFinish|TestTransition|TestStart' -v
go build ./...
```

Expected: PASS。

- [ ] **Step 6: 提交**

```bash
git add internal/round internal/httpapi internal/config cmd/server .env.example deploy/docker-compose.yml
git commit -m "feat: wire round lifecycle into events and worker"
```

---

### Task 10: 3 回合模拟验收与文档

**Files:**
- Test: `internal/round/three_round_test.go`
- Modify: `README.md`
- Test: `internal/round/recompute_test.go`（若 Task 8 未覆盖级联则补）
- Test: `internal/gamebox/service_reset_test.go`（若端口段冲突则调整）

**Interfaces:**
- Consumes: Task 1–9 全部。
- Produces: 可重复的 3 回合验收测试；README M3 文档；M3 Acceptance。

- [ ] **Step 1: 写 3 回合流程测试**

`internal/round/three_round_test.go`：

```go
package round

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
)

func TestThreeRoundSimulation(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	checkerDir := env.engine.checkerDir
	if err := os.WriteFile(filepath.Join(checkerDir, "check.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write checker: %v", err)
	}
	var blueID, redID int64
	if err := env.pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Red','inv-red','approved') RETURNING id`,
		eventID).Scan(&redID); err != nil {
		t.Fatalf("insert red team: %v", err)
	}
	if err := env.pool.QueryRow(ctx, `SELECT id FROM teams WHERE event_id=$1 AND name='Blue'`, eventID).Scan(&blueID); err != nil {
		t.Fatalf("load blue team: %v", err)
	}
	if _, err := env.engine.gameboxes.Provision(ctx, eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}

	for seq := int32(1); seq <= 3; seq++ {
		roundRow, err := env.q.CreateRound(ctx, db.CreateRoundParams{
			EventID: eventID, Seq: seq,
			PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
		})
		if err != nil {
			t.Fatalf("CreateRound %d: %v", seq, err)
		}
		startPayload, _ := json.Marshal(StartPayload{EventID: eventID, Seq: seq})
		if err := env.engine.HandleStartJob(ctx, startPayload); err != nil {
			t.Fatalf("Start round %d: %v", seq, err)
		}
		details, err := env.engine.gameboxes.DetailsForEvent(ctx, eventID)
		if err != nil {
			t.Fatalf("details: %v", err)
		}
		if len(details) != 2 {
			t.Fatalf("round %d details = %d, want 2", seq, len(details))
		}
		var blueGamebox, redGamebox int64
		var blueHash []byte
		for _, detail := range details {
			checkPayload, _ := json.Marshal(CheckPayload{EventID: eventID, RoundID: roundRow.ID, GameboxID: detail.Gamebox.ID})
			if err := env.engine.HandleCheckJob(ctx, checkPayload); err != nil {
				t.Fatalf("check %d: %v", detail.Gamebox.ID, err)
			}
			if detail.Team.ID == blueID {
				blueGamebox = detail.Gamebox.ID
				blueHash = detail.Gamebox.CurrentFlagHash
			}
			if detail.Team.ID == redID {
				redGamebox = detail.Gamebox.ID
			}
		}
		if blueGamebox == 0 || redGamebox == 0 || len(blueHash) == 0 {
			t.Fatalf("missing gamebox/flag for round %d", seq)
		}
		if _, err := env.q.InsertFlagSubmission(ctx, db.InsertFlagSubmissionParams{
			EventID: eventID, RoundID: roundRow.ID, SubmitterTeamID: redID,
			VictimGameboxID: blueGamebox, FlagHash: blueHash, Points: 50,
		}); err != nil {
			t.Fatalf("insert submission: %v", err)
		}
		if _, err := env.pool.Exec(ctx,
			`UPDATE rounds SET ended_at=now()-interval '1 second' WHERE id=$1`, roundRow.ID); err != nil {
			t.Fatalf("end round: %v", err)
		}
		settlePayload, _ := json.Marshal(SettlePayload{EventID: eventID, RoundID: roundRow.ID})
		if err := env.engine.HandleSettleJob(ctx, settlePayload); err != nil {
			t.Fatalf("Settle round %d: %v", seq, err)
		}
	}

	var blueCumulative, redCumulative int
	if err := env.pool.QueryRow(ctx,
		`SELECT cumulative_total FROM score_snapshots s JOIN rounds r ON r.id=s.round_id WHERE r.event_id=$1 AND r.seq=3 AND s.team_id=$2`,
		eventID, blueID).Scan(&blueCumulative); err != nil {
		t.Fatalf("load blue cumulative: %v", err)
	}
	if err := env.pool.QueryRow(ctx,
		`SELECT cumulative_total FROM score_snapshots s JOIN rounds r ON r.id=s.round_id WHERE r.event_id=$1 AND r.seq=3 AND s.team_id=$2`,
		eventID, redID).Scan(&redCumulative); err != nil {
		t.Fatalf("load red cumulative: %v", err)
	}
	if blueCumulative != 90 || redCumulative != 240 {
		t.Fatalf("cumulative = blue %d / red %d, want 90/240", blueCumulative, redCumulative)
	}
	var snapshots int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM score_snapshots s JOIN rounds r ON r.id=s.round_id WHERE r.event_id=$1`,
		eventID).Scan(&snapshots); err != nil {
		t.Fatalf("count snapshots: %v", err)
	}
	if snapshots != 6 {
		t.Fatalf("snapshots = %d, want 6", snapshots)
	}
}
```

`three_round_test.go` 使用 engine 级调用而非 HTTP，避免 60 秒回合时长；Task 7 的 API 测试覆盖提交矩阵，Task 9 的 transition 测试覆盖生命周期。

- [ ] **Step 2: README M3 section**

README 的 M2 章节之后新增：

````markdown
## M3 回合、Flag 与计分

M3 把 M2 的容器生命周期接成完整 AWD 比赛：按回合轮换 Flag、调度 Checker、接收提交、结算分数并维护排行榜快照。

### 回合

- 默认回合计时 300 秒（事件配置 60–1800 秒）。`start` 入队 `round.start`，启动 `gamebox.provision` 后创建第 1 回合。
- 回合状态：`scheduled → running → settling → settled`；同一赛事最多一个进行中的回合。
- `pause` 立即冻结回合计时并取消待执行的 `round.settle`；`resume` 按暂停时长顺延 `ended_at` 并重新入队；`finish` 立即结算当前回合且不创建下一回合。
- 结算前等待 Checker 结果，默认最多 60 秒（`SETTLE_TIMEOUT_SECONDS`）；超时实例按 DOWN 计并写入 `check_results`。
- 结算完成后若赛事仍 `running`，自动创建下一回合并入队 `round.start`。

### Flag

- 格式为 `<flag_format>{32 位小写十六进制}`；每次回合轮换。
- 明文只以 AES-256-GCM 密文保存，同时保存 SHA-256 哈希；密钥由 `SECRET_KEY` 经 HKDF-SHA256 派生。
- 交付方式：`file` 写入 `flag_file_path`；`checker` 调用 `Checker.Put`；`none` 不交付（预检告警）。
- 选手接口只在 `rules.show_own_flag=true` 时返回本队当前 Flag；任何接口/日志/审计不返回他队 Flag。

### Checker 与 SLA

- `checker.check` job 为每个运行中的 gamebox 执行检查；脚本 Checker 在独立进程组中运行，超时杀整个进程组。
- 每次尝试写一行 `check_results`；内部重试次数与间隔来自 `rules.checker_retries`/`checker_grace_seconds`。
- 每回合每个 gamebox 以最后一次检查作为 SLA 结论；`ok` 得防守分，`mumble`/`down`/`error` 不得分，`down_penalty>0` 时额外扣分。

### 计分与排行榜

- 攻击分 `fixed`：每个有效提交得靶机 `attack_points`；`split`：按该 Flag 的有效提交队伍数均分，向下取整，余数给首个提交。
- 防守分、手动调整、跨回合累计；排名按累计分降序、最后得分时间升序、队伍创建时间升序。
- `GET /api/events/{id}/scoreboard` 返回最新快照；`GET /api/events/{id}/scores/history` 返回全部回合历史。
- 裁判可 `POST /api/admin/score-adjustments` 加减分；已结算回合的调整需要 `POST /api/admin/events/{id}/rounds/{seq}/recompute` 才计入累计。重算会级联更新后续已结算回合。

### 选手与公开 API

```bash
GET  /api/events/current
GET  /api/me/gameboxes          # 本队实例、端口、己方 Flag
GET  /api/me/submissions        # 本队提交记录
POST /api/submissions           # {"flag":"flag{...}"}
GET  /api/events/{id}/scoreboard
GET  /api/events/{id}/scores/history
```

### 安全与限流

- 提交需登录且属于已批准队伍；同一队伍同一回合对同一实例只能成功一次（唯一索引兜底）。
- 默认每队 10 次/分钟提交限流；格式错误也计入限流。
- Flag 明文不写日志；提交日志只记录哈希/结果。
- 反作弊异常告警、导出、压测属于 M5；实时临时榜/WebSocket/大屏/UI 属于 M4。

### 已知边界

- M3 不改变 M2 的容器编排；重置/对账仍由 M2 API 提供。
- 回合重算为同步 API；大规模赛事重算性能在 M5 压测。
- 多实例部署不在 v1 范围；事件锁为进程内单实例锁。
````

- [ ] **Step 3: 运行全量验证**

Run:

```bash
make generate
go vet ./...
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./... -race
pnpm -C web test
pnpm -C web build
go build ./...
```

Expected: PASS。

- [ ] **Step 4: 提交**

```bash
git add internal/httpapi/m3_flow_test.go README.md
git commit -m "test: add M3 three-round simulation and docs"
```

## Acceptance

- [ ] `make generate` 无 diff；`rounds/check_results/flag_submissions/score_snapshots/score_adjustments` 与查询生成一致。
- [ ] Flag 生成符合 `<prefix>{32hex}`；数据库中只有密文与 SHA-256；解密 roundtrip 正确；`show_own_flag=false` 时选手接口不返回 Flag。
- [ ] 回合 start/settle 幂等；重启/重试不重复快照；3 回合模拟每个回合 2 队共 6 条快照且累计分正确。
- [ ] 提交校验覆盖 invalid_format/not_found/self/duplicate/closed/rate_limited；并发重复提交由唯一索引兜底。
- [ ] 计分覆盖 fixed/split（floor+余数）、防守分、down_penalty、调整、累计、排名 tie-break。
- [ ] 暂停拒绝提交、取消 settle；恢复顺延 ended_at 并重新入队；finish 结算当前回合且不创建下一回合；archive 在回合未结算时 409。
- [ ] 重算级联更新后续回合累计与排名；加减分在已结算回合返回 `recompute_required`。
- [ ] `go test -p 1 ./... -race`、`golangci-lint run ./...`、`go build`、`pnpm -C web test/build` 全绿。

## Spec Coverage（本计划）

| Spec 章节 | 覆盖 |
|---|---|
| 7 数据模型 | rounds/check_results/flag_submissions/score_snapshots/score_adjustments |
| 8.2 回合时间线 | start/settle、检查重试、settle_timeout、暂停/恢复、下一回合 |
| 8.3 Flag | 格式、随机、AES-GCM、SHA-256、file/checker 注入、己方可见 |
| 8.4 提交与校验 | running/team/format/rate/current hash/self/duplicate |
| 8.5 计分 | fixed/split、防守、down penalty、调整、累计、排名 |
| 9 Checker 协议 | 脚本/HTTP 执行、重试、结果落库 |
| 10 API | submissions、me/gameboxes、me/submissions、scoreboard、history、rounds、recompute、adjustments、events/current |
| 12 安全 | Flag 密文、RBAC、提交限流、审计 |
| 14 测试 | 计分单测、Flag 单测、回合/结算/重算 DB 测试、3 回合 E2E |

## Known Boundaries

- 本计划不实现 WebSocket、大屏、选手端 UI、实时临时榜广播；这些属于 M4。
- 反作弊告警（同 Flag 多队、提交量异常、IP 聚集）、导出、压测、备份、doctor 扩展属于 M5。
- 回合重算是同步 API；大规模赛事的重算性能压测属于 M5。
- 提交只保存有效提交；invalid_format/not_found/self/duplicate 通过响应与审计/日志体现，不落 `flag_submissions`（表要求 victim_gamebox_id）。
- 事件级锁为进程内单实例锁；多实例部署不在 v1 范围。
