# Shrike M1 Backend Implementation Plan (Plan 2A)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 实现 M1 的后端：赛事生命周期与配置、队伍/成员与 CSV 导入、靶机与 Checker 配置、预检校验、事件级 RBAC，使“创建草稿赛事并导入队伍、配置靶机、完成预检并进入 ready”通过 API 完整可用。

**Architecture:** 继续单 Go 进程 + PostgreSQL + sqlc。新增 `internal/event`（规则与状态机）、`internal/team`（邀请码/凭据）、`internal/target`（靶机与 Checker 配置校验）、`internal/preflight`（M1 配置预检；M2 接 Docker），HTTP 层按事件作用域做 RBAC。M1 不创建容器、不产生回合。

**Tech Stack:** Go 1.23+、chi v5、pgx v5、sqlc v1.27、golang-migrate、PostgreSQL 16、React（2B 再接 UI）。

**Spec:** `docs/superpowers/specs/2026-11-28-shrike-design.md`

## Plan Series

| 计划 | 内容 |
|---|---|
| 已完成 M0 | 认证、会话、RBAC 基座、部署、CI |
| **本计划 2A** | M1 后端：赛事/队伍/靶机/预检/事件 RBAC |
| 2B | M1 管理端 UI（事件向导、队伍导入、靶机管理） |
| 2C | M2 Docker 编排、Checker 运行器、端口池、对账、重置 |
| 3 | M3 回合/计分/提交/排行榜 |
| 4 | M4–M6 实时、大屏、安全、压测、验收 |

## Global Constraints

- Go 1.23+；module `github.com/decimo/shrike`；数据库 PostgreSQL 16。
- 所有时间 UTC，API RFC3339；响应中文文案，标识符英文。
- 事件状态机：`draft → preflight → registration(可选) → ready → running ⇄ paused → finished → archived`；非法跃迁 409；`start_at/end_at` 仅展示，开赛必须显式触发。
- 只有 `draft` 可修改赛事设置与靶机；队伍导入允许 `draft`/`registration`；预检只读。
- 赛事级 RBAC：`platform_admin` 全权；`event_staff.role='admin'` 管理本赛事；`referee` 只读 + 后续运维；队伍接口校验成员归属。
- 队伍按赛事隔离；`team_members` 在 `(event_id,user_id)` 上唯一；队名在赛事内唯一。
- CSV 导入缺失账号自动创建并生成随机初始密码，一次性返回凭据 CSV；已存在账号复用，密码留空。
- 靶机校验：镜像非空；端口 1–65535；`flag_delivery=file` 必须有绝对容器路径；`checker_type=script` 的脚本必须在 `CHECKER_DIR` 内、存在且可执行；`builtin_http` 配置必须可解析；`flag_delivery=checker` 不能用 builtin HTTP；`flag_delivery=none` 预检告警。
- 所有写操作写 `audit_logs`，新增 `event_id` 列；失败审计不得静默。
- 数据库测试使用 `TEST_DATABASE_URL`，未设置时 `t.Skip`；统一 `go test -p 1 ./...`。
- 一个任务一个 Conventional Commit。

## Review Focus

1. **赛事状态机边界**：`draft` 之外不能改靶机；`preflight` 失败必须停在原状态并返回逐项报告；`ready` 必须有已批准队伍和至少一个靶机。测试在 Task 3。
2. **事件级越权**：非本赛事 staff 不能读取/修改赛事、队伍、靶机；普通队员不能读取他队成员。测试在 Task 3/5/7。
3. **并发/唯一性**：两个请求同时用同一用户名加入同一赛事、或同一队名导入，必须一个成功一个 409，不能产生两条成员/队伍。测试在 Task 5/6。
4. **CSV 导入原子性**：任意一行非法或用户名冲突时整批回滚，不创建半个队伍；凭据只返回本次新建账号的密码。测试在 Task 6。
5. **Checker 路径穿越**：`checker_path` 为 `../...` 或指向 `CHECKER_DIR` 之外必须 400，绝不 `exec`。测试在 Task 7。
6. **预检与编辑锁**：事件离开 `draft` 后，靶机/设置的修改返回 409，且预检报告与实际靶机配置一致。测试在 Task 3/8。

---

### Task 1: M1 数据迁移与 sqlc 扩展

**Files:**
- Create: `internal/store/migrations/000002_events_teams_targets.up.sql`
- Create: `internal/store/migrations/000002_events_teams_targets.down.sql`
- Modify: `internal/store/schema.sql`
- Create: `internal/store/queries/events.sql`
- Create: `internal/store/queries/event_staff.sql`
- Create: `internal/store/queries/teams.sql`
- Create: `internal/store/queries/targets.sql`
- Generate: `internal/store/db/*.sql.go`
- Test: `internal/store/m1_migrate_test.go`

**Interfaces:**
- Consumes: 现有迁移/sqlc/`storetest`。
- Produces: 表 `events`、`event_staff`、`teams`、`team_members`、`targets`；`audit_logs.event_id`；sqlc 类型 `db.Event`、`db.Team`、`db.Target` 等。

- [ ] **Step 1: 写迁移存在性与默认值的失败测试**

`internal/store/m1_migrate_test.go`：

```go
package store_test

import (
	"context"
	"testing"

	"github.com/decimo/shrike/internal/store/storetest"
)

func TestM1TablesAndDefaults(t *testing.T) {
	pool := storetest.NewDB(t)
	ctx := context.Background()
	for _, table := range []string{"events", "event_staff", "teams", "team_members", "targets"} {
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
	var status string
	var duration int
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name, screen_token) VALUES ('e', 'tok') RETURNING status, round_duration_seconds`).
		Scan(&status, &duration); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	if status != "draft" || duration != 300 {
		t.Fatalf("defaults = %s/%d, want draft/300", status, duration)
	}
	var hasEventID bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name='audit_logs' AND column_name='event_id')`).
		Scan(&hasEventID); err != nil || !hasEventID {
		t.Fatalf("audit_logs.event_id missing: %v", err)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
cd /home/decimo/awd_platform/shrike/.worktrees/m1
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/store -run TestM1Tables -v
```

Expected: FAIL（表不存在）。

- [ ] **Step 3: 写 up/down 迁移**

`000002_events_teams_targets.up.sql`：

```sql
CREATE TABLE events (
    id                     BIGSERIAL PRIMARY KEY,
    name                   TEXT NOT NULL,
    description            TEXT NOT NULL DEFAULT '',
    status                 TEXT NOT NULL DEFAULT 'draft'
        CHECK (status IN ('draft','preflight','registration','ready','running','paused','finished','archived')),
    registration_mode      TEXT NOT NULL DEFAULT 'closed'
        CHECK (registration_mode IN ('closed','invite','open_approval')),
    start_at               TIMESTAMPTZ,
    end_at                 TIMESTAMPTZ,
    round_duration_seconds INTEGER NOT NULL DEFAULT 300
        CHECK (round_duration_seconds BETWEEN 60 AND 1800),
    rules                  JSONB NOT NULL DEFAULT '{}'::jsonb,
    flag_format            TEXT NOT NULL DEFAULT 'flag',
    public_scoreboard      BOOLEAN NOT NULL DEFAULT TRUE,
    screen_token           TEXT NOT NULL,
    created_by             BIGINT REFERENCES users(id) ON DELETE SET NULL,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX events_status_idx ON events (status);
CREATE INDEX events_screen_token_idx ON events (screen_token);

CREATE TABLE event_staff (
    event_id   BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role       TEXT NOT NULL CHECK (role IN ('admin','referee')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (event_id, user_id)
);
CREATE INDEX event_staff_user_idx ON event_staff (user_id);

CREATE TABLE teams (
    id          BIGSERIAL PRIMARY KEY,
    event_id    BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    logo_path   TEXT,
    affiliation TEXT NOT NULL DEFAULT '',
    invite_code TEXT NOT NULL UNIQUE,
    status      TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending','approved','rejected')),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (event_id, name)
);
CREATE INDEX teams_event_idx ON teams (event_id);

CREATE TABLE team_members (
    team_id    BIGINT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    event_id   BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    role       TEXT NOT NULL CHECK (role IN ('captain','member')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (team_id, user_id),
    UNIQUE (event_id, user_id)
);
CREATE INDEX team_members_user_idx ON team_members (user_id);

CREATE TABLE targets (
    id             BIGSERIAL PRIMARY KEY,
    event_id       BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    name           TEXT NOT NULL,
    description    TEXT NOT NULL DEFAULT '',
    image          TEXT NOT NULL,
    internal_port  INTEGER NOT NULL CHECK (internal_port BETWEEN 1 AND 65535),
    env            JSONB NOT NULL DEFAULT '{}'::jsonb,
    flag_delivery  TEXT NOT NULL DEFAULT 'file'
        CHECK (flag_delivery IN ('file','checker','none')),
    flag_file_path TEXT,
    checker_type   TEXT NOT NULL DEFAULT 'script'
        CHECK (checker_type IN ('script','builtin_http')),
    checker_path   TEXT,
    checker_config JSONB NOT NULL DEFAULT '{}'::jsonb,
    cpu_limit      NUMERIC(4,2) NOT NULL DEFAULT 1.0 CHECK (cpu_limit > 0 AND cpu_limit <= 8),
    memory_mb      INTEGER NOT NULL DEFAULT 512 CHECK (memory_mb BETWEEN 64 AND 8192),
    pids_limit     INTEGER NOT NULL DEFAULT 256 CHECK (pids_limit BETWEEN 16 AND 4096),
    attack_points  INTEGER NOT NULL DEFAULT 50 CHECK (attack_points >= 0),
    defense_points INTEGER CHECK (defense_points >= 0),
    enabled        BOOLEAN NOT NULL DEFAULT TRUE,
    order_index    INTEGER NOT NULL DEFAULT 0,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (event_id, name)
);
CREATE INDEX targets_event_idx ON targets (event_id);

ALTER TABLE audit_logs ADD COLUMN event_id BIGINT REFERENCES events(id) ON DELETE SET NULL;
CREATE INDEX audit_logs_event_idx ON audit_logs (event_id);
```

down：

```sql
DROP INDEX IF EXISTS audit_logs_event_idx;
ALTER TABLE audit_logs DROP COLUMN IF EXISTS event_id;
DROP TABLE IF EXISTS targets;
DROP TABLE IF EXISTS team_members;
DROP TABLE IF EXISTS teams;
DROP TABLE IF EXISTS event_staff;
DROP TABLE IF EXISTS events;
```

- [ ] **Step 4: 同步 schema.sql 并新增查询**

在 `internal/store/schema.sql` 末尾追加与 up 迁移相同的 `CREATE TABLE` 定义（含列与 CHECK，不含索引/`ALTER`），并把 `event_id BIGINT REFERENCES events(id) ON DELETE SET NULL` 加进 `audit_logs` 列定义。

新增查询文件（示例，按 sqlc 命名规范）：

`events.sql`：

```sql
-- name: CreateEvent :one
INSERT INTO events (name, description, registration_mode, start_at, end_at, round_duration_seconds, rules, flag_format, public_scoreboard, screen_token, created_by)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
RETURNING *;

-- name: GetEvent :one
SELECT * FROM events WHERE id = $1;

-- name: ListEvents :many
SELECT * FROM events ORDER BY created_at DESC;

-- name: ListEventsForStaff :many
SELECT e.* FROM events e
JOIN event_staff s ON s.event_id = e.id
WHERE s.user_id = $1
ORDER BY e.created_at DESC;

-- name: UpdateEvent :exec
UPDATE events
SET name=$2, description=$3, registration_mode=$4, start_at=$5, end_at=$6,
    round_duration_seconds=$7, rules=$8, flag_format=$9, public_scoreboard=$10, updated_at=now()
WHERE id=$1;

-- name: UpdateEventStatus :exec
UPDATE events SET status=$2, updated_at=now() WHERE id=$1;

-- name: DeleteEvent :exec
DELETE FROM events WHERE id=$1;

-- name: CountTargetsByEvent :one
SELECT count(*) FROM targets WHERE event_id=$1;

-- name: CountTargetsByEventEnabled :one
SELECT count(*) FROM targets WHERE event_id=$1 AND enabled=true;

-- name: CountApprovedTeamsByEvent :one
SELECT count(*) FROM teams WHERE event_id=$1 AND status='approved';

-- name: CountTeamsByEvent :one
SELECT count(*) FROM teams WHERE event_id=$1;
```

`event_staff.sql`：

```sql
-- name: UpsertEventStaff :exec
INSERT INTO event_staff (event_id, user_id, role) VALUES ($1,$2,$3)
ON CONFLICT (event_id,user_id) DO UPDATE SET role=EXCLUDED.role;

-- name: GetEventStaffRole :one
SELECT role FROM event_staff WHERE event_id=$1 AND user_id=$2;

-- name: ListEventStaff :many
SELECT s.user_id, u.username, s.role
FROM event_staff s JOIN users u ON u.id=s.user_id
WHERE s.event_id=$1 ORDER BY u.username;

-- name: DeleteEventStaff :exec
DELETE FROM event_staff WHERE event_id=$1 AND user_id=$2;
```

`teams.sql`：

```sql
-- name: CreateTeam :one
INSERT INTO teams (event_id, name, affiliation, invite_code, status)
VALUES ($1,$2,$3,$4,$5) RETURNING *;

-- name: GetTeam :one
SELECT * FROM teams WHERE id=$1;

-- name: GetTeamByInviteCode :one
SELECT * FROM teams WHERE invite_code=$1;

-- name: GetTeamForUser :one
SELECT t.* FROM teams t JOIN team_members m ON m.team_id=t.id
WHERE t.event_id=$1 AND m.user_id=$2;

-- name: ListTeamsByEvent :many
SELECT t.*, (SELECT count(*) FROM team_members m WHERE m.team_id=t.id) AS member_count
FROM teams t WHERE t.event_id=$1 ORDER BY t.created_at;

-- name: UpdateTeam :exec
UPDATE teams SET name=$2, affiliation=$3, updated_at=now() WHERE id=$1;

-- name: UpdateTeamStatus :exec
UPDATE teams SET status=$2, updated_at=now() WHERE id=$1;

-- name: DeleteTeam :exec
DELETE FROM teams WHERE id=$1;

-- name: AddTeamMember :exec
INSERT INTO team_members (team_id,user_id,event_id,role) VALUES ($1,$2,$3,$4);

-- name: GetTeamMember :one
SELECT * FROM team_members WHERE team_id=$1 AND user_id=$2;

-- name: ListTeamMembers :many
SELECT m.team_id, m.user_id, u.username, m.role, m.created_at
FROM team_members m JOIN users u ON u.id=m.user_id
WHERE m.team_id=$1 ORDER BY m.role, u.username;

-- name: CountTeamMembers :one
SELECT count(*) FROM team_members WHERE team_id=$1;

-- name: DeleteTeamMember :exec
DELETE FROM team_members WHERE team_id=$1 AND user_id=$2;

-- name: GetTeamByEventAndName :one
SELECT * FROM teams WHERE event_id=$1 AND name=$2;
```

`targets.sql`：

```sql
-- name: CreateTarget :one
INSERT INTO targets (event_id,name,description,image,internal_port,env,flag_delivery,flag_file_path,
  checker_type,checker_path,checker_config,cpu_limit,memory_mb,pids_limit,attack_points,defense_points,enabled,order_index)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18) RETURNING *;

-- name: GetTarget :one
SELECT * FROM targets WHERE id=$1;

-- name: ListTargetsByEvent :many
SELECT * FROM targets WHERE event_id=$1 ORDER BY order_index, id;

-- name: UpdateTarget :exec
UPDATE targets
SET name=$2, description=$3, image=$4, internal_port=$5, env=$6, flag_delivery=$7,
    flag_file_path=$8, checker_type=$9, checker_path=$10, checker_config=$11,
    cpu_limit=$12, memory_mb=$13, pids_limit=$14, attack_points=$15, defense_points=$16,
    enabled=$17, order_index=$18, updated_at=now()
WHERE id=$1;

-- name: DeleteTarget :exec
DELETE FROM targets WHERE id=$1;
```

新增 `audit.sql` 查询：

```sql
-- name: InsertEventAuditLog :exec
INSERT INTO audit_logs (actor_user_id, event_id, action, target_type, target_id, detail, ip)
VALUES ($1,$2,$3,$4,$5,$6,$7);
```

Run:

```bash
make generate
```

Expected: 生成 `db.Event`、`db.Team`、`db.Target`、`db.ListTeamsByEventRow` 等。

- [ ] **Step 5: 运行迁移测试与全量测试**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/store -run TestM1Tables -v
go build ./...
```

Expected: PASS。

- [ ] **Step 6: 提交**

```bash
git add internal/store
git commit -m "feat: add events, teams, targets schema and queries"
```

---

### Task 2: 赛事规则与状态机

**Files:**
- Create: `internal/event/rules.go`
- Create: `internal/event/state.go`
- Test: `internal/event/rules_test.go`
- Test: `internal/event/state_test.go`

**Interfaces:**
- Produces: `event.Rules`、`event.DefaultRules()`、`event.ParseRules(json.RawMessage) (Rules, error)`、`event.Status`、`event.Action`、`event.Next(current Status, action Action) (Status, bool)`、`event.CanEdit(event Status) bool`。

- [ ] **Step 1: 写规则与状态机失败测试**

```go
package event

import (
	"encoding/json"
	"testing"
)

func TestDefaultRulesAndParse(t *testing.T) {
	r := DefaultRules()
	if r.AttackPoints != 50 || r.DefensePoints != 30 || r.MaxTeamSize != 4 || r.AttackMode != "fixed" {
		t.Fatalf("defaults = %+v", r)
	}
	got, err := ParseRules(json.RawMessage(`{"attack_points":80,"max_team_size":6}`))
	if err != nil {
		t.Fatal(err)
	}
	if got.AttackPoints != 80 || got.MaxTeamSize != 6 || got.DefensePoints != 30 {
		t.Fatalf("merge = %+v", got)
	}
	if err := (Rules{AttackMode: "x"}).Validate(); err == nil {
		t.Fatal("invalid attack_mode accepted")
	}
}

func TestStateMachine(t *testing.T) {
	ok := [][2]string{
		{"draft", "preflight"}, {"preflight", "registration"}, {"registration", "ready"},
		{"ready", "running"}, {"running", "paused"}, {"paused", "running"},
		{"running", "finished"}, {"finished", "archived"},
	}
	for _, c := range ok {
		if _, valid := Next(Status(c[0]), Action(c[1])); !valid {
			t.Fatalf("%s -> %s should be valid", c[0], c[1])
		}
	}
	if _, valid := Next(StatusDraft, ActionStart); valid {
		t.Fatal("draft -> running must be rejected")
	}
	if CanEdit(StatusReady) {
		t.Fatal("ready must not be editable")
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/event -v`
Expected: FAIL，包不存在。

- [ ] **Step 3: 实现规则**

`internal/event/rules.go`：

```go
package event

import (
	"encoding/json"
	"fmt"
)

type Rules struct {
	AttackPoints         int    `json:"attack_points"`
	DefensePoints        int    `json:"defense_points"`
	DownPenalty          int    `json:"down_penalty"`
	AttackMode           string `json:"attack_mode"`
	CheckerRetries       int    `json:"checker_retries"`
	CheckerGraceSeconds  int    `json:"checker_grace_seconds"`
	ShowOwnFlag          bool   `json:"show_own_flag"`
	SelfReset            string `json:"self_reset"`
	MaxTeamSize          int    `json:"max_team_size"`
	TeardownDelaySeconds int    `json:"teardown_delay_seconds"`
}

func DefaultRules() Rules {
	return Rules{
		AttackPoints: 50, DefensePoints: 30, DownPenalty: 0, AttackMode: "fixed",
		CheckerRetries: 2, CheckerGraceSeconds: 30, ShowOwnFlag: true,
		SelfReset: "off", MaxTeamSize: 4, TeardownDelaySeconds: 600,
	}
}

func ParseRules(raw json.RawMessage) (Rules, error) {
	r := DefaultRules()
	if len(raw) == 0 {
		return r, nil
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return Rules{}, fmt.Errorf("rules: %w", err)
	}
	if err := r.Validate(); err != nil {
		return Rules{}, err
	}
	return r, nil
}

func (r Rules) Validate() error {
	if r.AttackPoints < 0 || r.AttackPoints > 1000 {
		return fmt.Errorf("attack_points must be 0-1000")
	}
	if r.DefensePoints < 0 || r.DefensePoints > 1000 {
		return fmt.Errorf("defense_points must be 0-1000")
	}
	if r.DownPenalty < 0 || r.DownPenalty > 1000 {
		return fmt.Errorf("down_penalty must be 0-1000")
	}
	if r.AttackMode != "fixed" && r.AttackMode != "split" {
		return fmt.Errorf("attack_mode must be fixed or split")
	}
	if r.CheckerRetries < 0 || r.CheckerRetries > 5 {
		return fmt.Errorf("checker_retries must be 0-5")
	}
	if r.CheckerGraceSeconds < 0 || r.CheckerGraceSeconds > 300 {
		return fmt.Errorf("checker_grace_seconds must be 0-300")
	}
	if r.SelfReset != "off" && r.SelfReset != "cooldown" {
		return fmt.Errorf("self_reset must be off or cooldown")
	}
	if r.MaxTeamSize < 1 || r.MaxTeamSize > 10 {
		return fmt.Errorf("max_team_size must be 1-10")
	}
	if r.TeardownDelaySeconds < 0 || r.TeardownDelaySeconds > 3600 {
		return fmt.Errorf("teardown_delay_seconds must be 0-3600")
	}
	return nil
}
```

`internal/event/state.go`：

```go
package event

type Status string

const (
	StatusDraft        Status = "draft"
	StatusPreflight    Status = "preflight"
	StatusRegistration Status = "registration"
	StatusReady        Status = "ready"
	StatusRunning      Status = "running"
	StatusPaused       Status = "paused"
	StatusFinished     Status = "finished"
	StatusArchived     Status = "archived"
)

type Action string

const (
	ActionPreflight         Action = "preflight"
	ActionOpenRegistration  Action = "open_registration"
	ActionCloseRegistration Action = "close_registration"
	ActionReady             Action = "ready"
	ActionStart             Action = "start"
	ActionPause             Action = "pause"
	ActionResume            Action = "resume"
	ActionFinish            Action = "finish"
	ActionArchive           Action = "archive"
	ActionRevertDraft       Action = "revert_draft"
)

var transitions = map[Status]map[Action]Status{
	StatusDraft:        {ActionPreflight: StatusPreflight, ActionOpenRegistration: StatusRegistration, ActionArchive: StatusArchived},
	StatusPreflight:    {ActionOpenRegistration: StatusRegistration, ActionReady: StatusReady, ActionRevertDraft: StatusDraft},
	StatusRegistration: {ActionReady: StatusReady, ActionRevertDraft: StatusDraft},
	StatusReady:        {ActionStart: StatusRunning, ActionRevertDraft: StatusDraft},
	StatusRunning:      {ActionPause: StatusPaused, ActionFinish: StatusFinished},
	StatusPaused:       {ActionResume: StatusRunning, ActionFinish: StatusFinished},
	StatusFinished:     {ActionArchive: StatusArchived},
}

func Next(current Status, action Action) (Status, bool) {
	next, ok := transitions[current][action]
	return next, ok
}

func CanEdit(s Status) bool { return s == StatusDraft }
```

- [ ] **Step 4: 运行测试并提交**

Run: `go test ./internal/event -v`
Expected: PASS。

```bash
git add internal/event
git commit -m "feat: add event rules and lifecycle state machine"
```

---

### Task 3: 赛事 CRUD、事件级 RBAC 与预检校验

**Files:**
- Create: `internal/preflight/preflight.go`
- Test: `internal/preflight/preflight_test.go`
- Create: `internal/httpapi/event_access.go`
- Create: `internal/httpapi/event_admin.go`
- Test: `internal/httpapi/event_admin_test.go`
- Modify: `internal/httpapi/router.go`
- Modify: `internal/httpapi/handlers.go`（增加 `auditEvent`）

**Interfaces:**
- Consumes: `db.Queries`、`event.Rules/Status/Action`、`target` 校验（Task 7 提供；Task 3 先用 `preflight.TargetValidator` 接口占位为函数类型，Task 7 注入具体实现）。
- Produces: `preflight.Runner{Queries, CheckerDir, PublicHost, ValidateTarget func(...)}`、`preflight.Check`、`preflight.Run`；HTTP `eventAccess`、`auditEvent`、事件 CRUD/transition/preflight 端点。

> 说明：Task 3 先建立 `preflight.Check` 与事件流程；靶机详细校验在 Task 7 实现并注入。本任务用 `ValidateTarget func(db.Target) []preflight.FieldError` 函数字段，测试里传 stub；Task 7 替换为真实校验。

- [ ] **Step 1: 写事件 API 的失败测试**

覆盖：
- 平台管理员创建事件 → 201，`status=draft`、`screen_token` 非空、rules 默认值落库。
- 非平台管理员创建 → 403。
- 创建靶机后再预检：无靶机 → 400 报告；注入 stub 校验通过 + 1 个 approved team + 1 个 target → transition `preflight` 200；`ready` 200。
- `draft` 之外 PATCH 设置 → 409。
- 非本赛事 staff 读取 → 403。

测试使用现有 `storetest.NewDB`、`newTestUserSession`；新增一个带 CSRF 的 POST 帮助函数。完整测试：

```go
func postJSONCSRF(t *testing.T, h http.Handler, path, token, csrf string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestEventCreateDefaultsAndRBAC(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	adminToken, adminCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	memberToken, memberCSRF, _ := newTestUserSession(t, pool, q, "member", "user")
	h := New(Deps{
		Cfg:     config.Config{AppEnv: "development"},
		Pool:    pool,
		Queries: q,
		Preflight: preflight.Runner{
			Queries: q, PublicHost: "127.0.0.1",
			ValidateTarget: func(db.Target) []preflight.FieldError { return nil },
		},
	})

	body := map[string]any{
		"name": "Spring AWD", "registration_mode": "closed",
		"round_duration_seconds": 300,
		"rules": map[string]any{"attack_points": 80, "max_team_size": 4},
	}
	rec := postJSONCSRF(t, h, "/api/admin/events", adminToken, adminCSRF, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d body = %s", rec.Code, rec.Body.String())
	}
	var created struct {
		ID          int64  `json:"id"`
		Status      string `json:"status"`
		ScreenToken string `json:"screen_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	if created.Status != "draft" || created.ScreenToken == "" {
		t.Fatalf("unexpected created event: %+v", created)
	}

	rec = postJSONCSRF(t, h, "/api/admin/events", memberToken, memberCSRF, body)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member create status = %d, want 403", rec.Code)
	}

	rec = postJSONCSRF(t, h, fmt.Sprintf("/api/admin/events/%d/preflight", created.ID), adminToken, adminCSRF, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("preflight status = %d body = %s", rec.Code, rec.Body.String())
	}
	var report struct {
		OK     bool             `json:"ok"`
		Checks []preflight.Check `json:"checks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode preflight: %v", err)
	}
	if report.OK {
		t.Fatalf("preflight without targets/teams must not be ok")
	}

	if err := q.UpdateEventStatus(context.Background(), db.UpdateEventStatusParams{ID: created.ID, Status: "ready"}); err != nil {
		t.Fatalf("force status: %v", err)
	}
	req := httptest.NewRequest(http.MethodPatch, fmt.Sprintf("/api/admin/events/%d", created.ID), bytes.NewReader([]byte(`{"name":"x"}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", adminCSRF)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: adminToken})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("patch non-draft status = %d, want 409", rec.Code)
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run TestEvent -v
```

Expected: FAIL（路由/类型缺失）。

- [ ] **Step 3: 实现预检服务**

`internal/preflight/preflight.go`：

```go
package preflight

import (
	"context"
	"fmt"

	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/store/db"
)

type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

type Check struct {
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

type Runner struct {
	Queries        *db.Queries
	CheckerDir     string
	PublicHost     string
	ValidateTarget func(db.Target) []FieldError
	// M2 将注入 Orchestrator/镜像检查；M1 不创建容器。
}

func (r Runner) Run(ctx context.Context, eventID int64) ([]Check, error) {
	ev, err := r.Queries.GetEvent(ctx, eventID)
	if err != nil {
		return nil, err
	}
	checks := []Check{{Name: "event", OK: true, Message: ev.Name}}
	if ev.Status == event.StatusArchived {
		return append(checks, Check{Name: "event_status", OK: false, Message: "event archived"}), nil
	}
	if r.PublicHost == "" {
		checks = append(checks, Check{Name: "public_host", OK: false, Message: "PUBLIC_HOST is empty"})
	} else {
		checks = append(checks, Check{Name: "public_host", OK: true, Message: r.PublicHost})
	}

	targets, err := r.Queries.ListTargetsByEvent(ctx, eventID)
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		checks = append(checks, Check{Name: "targets", OK: false, Message: "至少需要一个靶机"})
	} else {
		checks = append(checks, Check{Name: "targets", OK: true, Message: fmt.Sprintf("%d 个靶机", len(targets))})
	}
	for _, t := range targets {
		if !t.Enabled {
			continue
		}
		var fieldErrs []FieldError
		if r.ValidateTarget != nil {
			fieldErrs = r.ValidateTarget(t)
		}
		if len(fieldErrs) > 0 {
			checks = append(checks, Check{Name: "target:" + t.Name, OK: false, Message: fieldErrs[0].Field + ": " + fieldErrs[0].Message})
		} else {
			checks = append(checks, Check{Name: "target:" + t.Name, OK: true, Message: "ok"})
		}
	}

	approved, err := r.Queries.CountApprovedTeamsByEvent(ctx, eventID)
	if err != nil {
		return nil, err
	}
	if approved == 0 {
		checks = append(checks, Check{Name: "teams", OK: false, Message: "至少需要一支已批准队伍"})
	} else {
		checks = append(checks, Check{Name: "teams", OK: true, Message: fmt.Sprintf("%d 支队伍", approved)})
	}
	return checks, nil
}

func AllOK(checks []Check) bool {
	for _, c := range checks {
		if !c.OK {
			return false
		}
	}
	return true
}
```

- [ ] **Step 4: 实现事件 RBAC 与审计辅助**

`internal/httpapi/event_access.go`：

```go
package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
)

type eventRole string

const (
	eventRoleNone         eventRole = ""
	eventRoleAdmin        eventRole = "admin"
	eventRoleReferee      eventRole = "referee"
	eventRolePlatformRoot eventRole = "platform_admin"
)

func (h *Handlers) eventRole(ctx context.Context, eventID, userID int64, globalRole string) eventRole {
	if globalRole == "platform_admin" {
		return eventRolePlatformRoot
	}
	role, err := h.q.GetEventStaffRole(ctx, db.GetEventStaffRoleParams{EventID: eventID, UserID: userID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return eventRoleNone
		}
		return eventRoleNone
	}
	return eventRole(role)
}

func (h *Handlers) requireEventRole(w http.ResponseWriter, r *http.Request, eventID int64, allowed ...eventRole) bool {
	su, _ := sessionFrom(r.Context())
	role := h.eventRole(r.Context(), eventID, su.UserID, su.Role)
	for _, a := range allowed {
		if role == a {
			return true
		}
	}
	writeError(w, http.StatusForbidden, "forbidden", "无权访问该赛事")
	return false
}
```

（需要 import `github.com/decimo/shrike/internal/store/db`。）

`auditEvent` 加入 `handlers.go`（补 `strconv` import）：

```go
func (h *Handlers) auditEvent(r *http.Request, actor *int64, eventID int64, action string, detail any) {
	raw, err := json.Marshal(detail)
	if err != nil {
		h.log.Warn("event audit detail marshal failed", "error", err)
		raw = []byte(`{"error":"detail_marshal_failed"}`)
	}
	var actorID pgtype.Int8
	if actor != nil {
		actorID = pgtype.Int8{Int64: *actor, Valid: true}
	}
	if err := h.q.InsertEventAuditLog(r.Context(), db.InsertEventAuditLogParams{
		ActorUserID: actorID,
		EventID:     pgtype.Int8{Int64: eventID, Valid: eventID > 0},
		Action:      action,
		TargetType:  pgtype.Text{String: "event", Valid: true},
		TargetID:    pgtype.Text{String: strconv.FormatInt(eventID, 10), Valid: eventID > 0},
		Detail:      raw,
		Ip:          h.clientIP(r),
	}); err != nil {
		h.log.Error("event audit insert failed", "action", action, "error", err)
	}
}
```

- [ ] **Step 5: 实现事件 CRUD/transition/preflight 端点**

`internal/httpapi/event_admin.go` 需实现：

- `GET /api/admin/events`：平台管理员列出全部；其他返回 `ListEventsForStaff`。
- `POST /api/admin/events`：仅 `platform_admin`。请求字段 `name,description,registration_mode,start_at,end_at,round_duration_seconds,rules,flag_format,public_scoreboard`；校验名称 1–64、模式枚举、时间范围、`event.ParseRules`；生成 32 hex `screen_token`；写审计 `event.created`。
- `GET /api/admin/events/{id}`：平台管理员或 staff。
- `PATCH /api/admin/events/{id}`：平台管理员或 event admin；事件必须 `draft`；校验规则；写审计 `event.updated`。
- `DELETE /api/admin/events/{id}`：仅平台管理员；状态 `draft`/`archived`；写审计 `event.deleted`。
- `POST /api/admin/events/{id}/preflight`：event admin；运行 `h.preflight.Run`；返回 `{"checks":[...],"ok":bool}`。
- `POST /api/admin/events/{id}/transition`：event admin；动作映射到 `event.Action`；`preflight` 先跑预检，失败 400 `{"error":{"code":"preflight_failed",...},"checks":[...]}`；`ready` 需预检通过且 approved teams>0；其他动作按状态机；写审计 `event.status_changed`（含 from/to）。

错误码约定：`event_not_editable`（409）、`invalid_transition`（409）、`preflight_failed`（400）。

路由（`router.go`，使用平铺路径避免 chi 尾斜杠差异）：

```go
r.Get("/admin/events", h.requireSession(h.listEvents))
r.Post("/admin/events", h.requireAdmin(h.createEvent))
r.Route("/admin/events/{id}", func(r chi.Router) {
	r.Get("/", h.requireSession(h.getEvent))
	r.Patch("/", h.requireSession(h.updateEvent))
	r.Delete("/", h.requireAdmin(h.deleteEvent))
	r.Post("/preflight", h.requireSession(h.runPreflight))
	r.Post("/transition", h.requireSession(h.transitionEvent))
})
```

（`requireAdmin` 是平台管理员；事件级检查在 handler 内完成。`GET /admin/events/{id}` 与 `GET /admin/events/{id}/` 都需要可访问时，在 handler 内同时注册两条或客户端统一带尾斜杠。）

- [ ] **Step 6: 运行测试并提交**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/preflight ./internal/httpapi -run 'TestEvent|TestPreflight' -v
go test -p 1 ./... 
go vet ./...
```

Expected: PASS。

```bash
git add internal/preflight internal/httpapi
git commit -m "feat: add event lifecycle, event RBAC, and preflight checks"
```

---

### Task 4: 赛事 staff 管理

**Files:**
- Create: `internal/httpapi/event_staff.go`
- Test: `internal/httpapi/event_staff_test.go`
- Modify: `internal/httpapi/router.go`

**Interfaces:**
- Consumes: `eventRole`、`db.UpsertEventStaff/ListEventStaff/DeleteEventStaff`、`GetUserByUsername`。
- Produces: `/api/admin/events/{id}/staff` 的 GET/POST/DELETE。

- [ ] **Step 1: 写失败测试**

- 平台管理员添加 `referee` → 201；重复添加改为更新角色。
- 非平台管理员添加 → 403。
- event staff 可列出本赛事 staff；非 staff → 403。
- 删除 staff → 204；再次删除 → 404。

- [ ] **Step 2: 运行确认失败**

Run: `TEST_DATABASE_URL=... go test -p 1 ./internal/httpapi -run TestEventStaff -v`
Expected: FAIL（路由缺失）。

- [ ] **Step 3: 实现端点**

请求：`{"username":"alice","role":"admin|referee"}`。
- 仅 `platform_admin` 可 POST/DELETE；GET 允许平台管理员或本赛事 staff。
- 用户不存在 → 404 `user_not_found`；role 非法 → 400。
- 审计：`event.staff_added` / `event.staff_removed`。
- 返回 `{"user_id":..., "username":..., "role":...}`。

路由加入 `/admin/events/{id}/staff`。

- [ ] **Step 4: 运行测试并提交**

Run: `TEST_DATABASE_URL=... go test -p 1 ./internal/httpapi -run TestEventStaff -v`
Expected: PASS。

```bash
git add internal/httpapi
git commit -m "feat: add event staff management"
```

---

### Task 5: 队伍、邀请码与成员

**Files:**
- Create: `internal/team/team.go`
- Test: `internal/team/team_test.go`
- Create: `internal/httpapi/teams.go`
- Test: `internal/httpapi/teams_test.go`
- Modify: `internal/httpapi/router.go`

**Interfaces:**
- Produces: `team.NewInviteCode() (string, error)`、`team.ValidName(string) error`、`team.CredentialPassword() (string, error)`；玩家/管理端队伍 API。
- Consumes: `db` 队伍查询、`event.ParseRules`、`auth.HashPassword`（CSV 任务）。

- [ ] **Step 1: 写失败测试**

- 注册模式下创建队伍 → 201，创建者为 captain，邀请码非空；重复队名 → 409。
- `closed` 模式创建 → 403 `registration_closed`。
- 用邀请码加入 → 201；同一用户再次加入同赛事 → 409；超过 `max_team_size` → 409。
- 管理员批准 pending 队伍 → approved；拒绝 → rejected；非本赛事 staff → 403。
- 队长改队名；非队长 → 403；队员读取他队 → 403。
- 并发：同一用户同时用两个邀请码加入 → 一个成功一个 409（依赖 `UNIQUE(event_id,user_id)`）。

- [ ] **Step 2: 运行确认失败**

Run: `TEST_DATABASE_URL=... go test -p 1 ./internal/httpapi -run TestTeam -v`
Expected: FAIL。

- [ ] **Step 3: 实现 team 辅助与 handler**

`internal/team/team.go`：

```go
package team

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
)

func NewInviteCode() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func ValidName(name string) error {
	name = strings.TrimSpace(name)
	if len(name) < 2 || len(name) > 64 {
		return fmt.Errorf("队名需为 2–64 个字符")
	}
	return nil
}

func CredentialPassword() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b)[:16], nil
}
```

Handler 规则：

- `POST /api/teams`（登录）：body `{event_id,name,affiliation}`；事件必须 `registration`；`registration_mode != closed`；用户在该赛事无队伍；队名合法；创建队伍 + captain 成员；`open_approval` → pending，`invite` → approved；邀请码唯一冲突重试 3 次；审计。
- `POST /api/teams/join`：body `{invite_code}`；队必须 approved；事件 `registration`；成员数 < `event.Rules.MaxTeamSize`；插入 member；唯一冲突 409。
- `GET /api/teams/{id}`：member 或 event staff/platform admin。
- `PATCH /api/teams/{id}`：captain，事件 `registration`；只允许 `name,affiliation`。
- `GET /api/teams/{id}/members`：member 或 staff。
- `DELETE /api/teams/{id}/members/{userID}`：captain，不能删自己。
- `GET /api/admin/events/{id}/teams`：event staff；返回 member_count。
- `PATCH /api/admin/events/{id}/teams/{teamID}`：event admin；body `{status:"approved|rejected"}`；pending 才可变更；审计。
- 解析事件规则用 `event.ParseRules(ev.Rules)`。

- [ ] **Step 4: 运行测试并提交**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/team ./internal/httpapi -run 'TestTeam' -v
```

Expected: PASS。

```bash
git add internal/team internal/httpapi
git commit -m "feat: add teams, invite codes, and team management"
```

---

### Task 6: CSV 批量导入与一次性凭据

**Files:**
- Create: `internal/team/importer.go`
- Test: `internal/team/importer_test.go`
- Create: `internal/httpapi/team_import.go`
- Test: `internal/httpapi/team_import_test.go`
- Modify: `internal/httpapi/router.go`

**Interfaces:**
- Produces: `team.ImportRow`、`team.ParseCSV(io.Reader, maxTeamSize int) ([]ImportRow, error)`、`team.CredentialsCSV([]Credential) ([]byte, error)`；`POST /api/admin/events/{id}/teams/import`。
- Consumes: `db` 用户/队伍查询、`auth.HashPassword`、`team.CredentialPassword`。

CSV 格式（带表头）：

```csv
team_name,affiliation,captain_username,member_usernames
Blue Team,CS,alice,bob;carol
```

- [ ] **Step 1: 写失败测试**

- 合法 CSV：创建 2 支队伍、4 个用户；返回凭据 CSV，新建用户密码非空，已存在用户密码为空。
- 队名重复 → 400，零写入。
- 成员数超过 `max_team_size` → 400，零写入。
- 同一用户名出现在两支队伍 → 400，零写入。
- 非本赛事 staff → 403；事件 `ready` → 409。
- 凭据响应 `Content-Type: text/csv`。

- [ ] **Step 2: 运行确认失败**

Run: `TEST_DATABASE_URL=... go test -p 1 ./internal/team ./internal/httpapi -run 'TestImport' -v`
Expected: FAIL。

- [ ] **Step 3: 实现解析与导入**

`ParseCSV` 校验表头、行数 ≤ 500、每行 trim、队名/单位长度、用户名合法性（复用 `httpapi.validateUsername` 不可跨包；在 `team` 包内实现 `ValidUsername`，或把校验移到 `internal/team` 并在 httpapi 复用）。建议把用户名/密码规则移到 `internal/account` 包，M0 的 `httpapi/validate.go` 改为调用它；本任务可先保留 httpapi 校验，导入层只校验非空/长度。

导入事务（`internal/team/importer.go`）：

```go
type Credential struct {
	Username string
	Password string
	Team     string
}

type ImportResult struct {
	Teams       int
	Users       int
	Credentials []Credential
}

func Import(ctx context.Context, pool *pgxpool.Pool, q *db.Queries, eventID int64, rows []ImportRow, maxTeamSize int) (ImportResult, error)
```

- 单事务：`SELECT pg_advisory_xact_lock(hashtext('team-import:'||eventID))` 串行化同赛事导入。
- 对每行：检查队名唯一；解析 captain + members，去重；长度 ≤ maxTeamSize；每个用户名在 `(event_id,user_id)` 唯一。
- 用户：`GetUserByUsername`；不存在则 `auth.HashPassword` 生成密码并 `CreateUser`；收集凭据。
- 创建 team（status approved，邀请码）+ members（captain/member）。
- 任意错误回滚并返回带行号的错误。
- 审计 `event.teams_imported`，detail `{teams,users}`。

HTTP handler 读取 `text/csv` body（`http.MaxBytesReader` 2MB），调用解析/导入，返回凭据 CSV：

```go
w.Header().Set("Content-Type", "text/csv; charset=utf-8")
w.Header().Set("Content-Disposition", `attachment; filename="credentials.csv"`)
w.WriteHeader(http.StatusCreated)
_, _ = w.Write(creds)
```

- [ ] **Step 4: 运行测试并提交**

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/team ./internal/httpapi -run 'TestImport' -v
```

Expected: PASS。

```bash
git add internal/team internal/httpapi
git commit -m "feat: add CSV team import with one-time credentials"
```

---

### Task 7: 靶机配置与 Checker 校验

**Files:**
- Create: `internal/target/target.go`
- Create: `internal/target/checker.go`
- Test: `internal/target/target_test.go`
- Create: `internal/httpapi/targets.go`
- Test: `internal/httpapi/targets_test.go`
- Modify: `internal/httpapi/router.go`
- Modify: `internal/httpapi/event_admin.go`（把真实 `target.Validate` 注入 preflight）

**Interfaces:**
- Produces: `target.Input`、`target.FieldError`、`target.Validate(Input, checkerDir string) []FieldError`、`target.ValidateDB(db.Target, checkerDir string) []FieldError`、`target.ParseBuiltinHTTP([]byte) (BuiltinHTTP, error)`。
- Consumes: `db` 靶机查询、`event.CanEdit`、`eventRole`。

- [ ] **Step 1: 写校验失败测试**

覆盖：
- 合法 script/file 靶机通过。
- `flag_delivery=file` 缺 `flag_file_path` → 错误。
- `flag_delivery=checker` + `checker_type=builtin_http` → 错误。
- `checker_type=script` 且 `checker_path=../evil.sh` → 错误（穿越）。
- script 指向 `CHECKER_DIR` 外 → 错误。
- 不可执行脚本 → 错误。
- builtin HTTP 缺 `{host}`/`{port}`、非法 method、空 expected_status → 错误。
- 端口 0/70000、memory 8、cpu 9、pids 4 → 错误。

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/target -v`
Expected: FAIL。

- [ ] **Step 3: 实现校验**

`internal/target/target.go`：

```go
package target

type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

type Input struct {
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	Image         string            `json:"image"`
	InternalPort  int               `json:"internal_port"`
	Env           map[string]string `json:"env"`
	FlagDelivery  string            `json:"flag_delivery"`
	FlagFilePath  string            `json:"flag_file_path"`
	CheckerType   string            `json:"checker_type"`
	CheckerPath   string            `json:"checker_path"`
	CheckerConfig []byte            `json:"checker_config"`
	CPULimit      float64           `json:"cpu_limit"`
	MemoryMB      int               `json:"memory_mb"`
	PIDsLimit     int               `json:"pids_limit"`
	AttackPoints  int               `json:"attack_points"`
	DefensePoints *int              `json:"defense_points"`
	Enabled       bool              `json:"enabled"`
	OrderIndex    int               `json:"order_index"`
}
```

实现 `Validate`：

- name 1–64；image 1–255；port 1–65535；env 键 `^[A-Za-z_][A-Za-z0-9_]*$`，值 ≤1024；flag_delivery 枚举；file 路径必须 `path.IsAbs`；
- checker_type 枚举；script 必须 `filepath.IsAbs`? 存相对路径；用 `filepath.Clean` 后拼接 `checkerDir`，`filepath.Abs` 前缀检查；`os.Stat` 且 `mode&0111 != 0`；
- builtin_http 调 `ParseBuiltinHTTP`；
- `flag_delivery=checker` 时 checker_type 必须是 script；
- cpu 0.1–8；memory 64–8192；pids 16–4096；points 0–1000；order ≥0；
- `DefensePoints == nil` 允许（继承赛事）。

`checker.go`：

```go
type BuiltinHTTP struct {
	URL           string `json:"url"`
	Method        string `json:"method"`
	ExpectedStatus []int `json:"expected_status"`
	BodyContains  string `json:"body_contains"`
	TimeoutMS     int    `json:"timeout_ms"`
	TLSSkipVerify bool   `json:"tls_skip_verify"`
}

func ParseBuiltinHTTP(raw []byte) (BuiltinHTTP, error)
```

校验 URL 同时包含 `{host}` 与 `{port}`；method GET/POST/HEAD；expected 1–10 个、100–599；timeout 100–60000。

`ValidateDB(t db.Target, checkerDir string) []FieldError` 把 DB 行转 `Input`（env/checker_config 反序列化）后调用 `Validate`，供 preflight 注入。

- [ ] **Step 4: 实现靶机 API**

- `GET /api/admin/events/{id}/targets`：event staff。
- `POST /api/admin/events/{id}/targets`：event admin，事件必须 `draft`；校验；写审计 `target.created`。
- `PATCH /api/admin/events/{id}/targets/{targetID}`：event admin，事件 `draft`；校验；审计 `target.updated`。
- `DELETE ...`：event admin，事件 `draft`；审计 `target.deleted`。
- 返回 400 `invalid_target` + `fields`。
- 事件离开 draft → 409 `event_not_editable`。
- 靶机必须属于该 event（404 否则）。

路由加入 `/admin/events/{id}/targets`。

- [ ] **Step 5: 把真实校验注入预检并运行测试**

在 `internal/config/config.go` 增加 `PublicHost string`（env `PUBLIC_HOST`，默认空），加入 `.env.example` 与 config 测试。在 `cmd/server/main.go` 构造 `preflight.Runner{Queries: queries, CheckerDir: cfg.CheckerDir, PublicHost: cfg.PublicHost, ValidateTarget: func(t db.Target) []preflight.FieldError { return target.ValidateDB(t, cfg.CheckerDir) }}`，通过 `httpapi.Deps.Preflight` 注入。

Run:

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/target ./internal/httpapi -run 'TestTarget|TestPreflight' -v
```

Expected: PASS。

- [ ] **Step 6: 提交**

```bash
git add internal/target internal/httpapi cmd/server/main.go internal/config .env.example
git commit -m "feat: add target configuration and checker validation"
```

---

### Task 8: 端到端 API 验收与文档

**Files:**
- Test: `internal/httpapi/m1_flow_test.go`
- Modify: `README.md`
- Create: `docs/api/m1.md`（可选，如不建则 README 内联）
- Modify: `Makefile`（如需要）

**Interfaces:**
- Consumes: 前 7 个任务全部端点。
- Produces: 一条可重复的 M1 验收测试：建赛 → 配靶机 → 导入队伍 → 预检 → ready；README 的 M1 API/运行说明。

- [ ] **Step 1: 写完整流程测试**

使用真实 DB + `httpapi.New` + 平台管理员会话：

1. `POST /api/admin/events` 创建 draft 赛事（rules 默认 + `max_team_size=4`）。
2. 创建临时 checker 文件（`t.TempDir()`，写入 `#!/bin/sh\nexit 0\n`，chmod 0755），配置 `Deps.Cfg.CheckerDir` 并注入真实 `preflight.Runner` 的 `ValidateTarget`。
3. `POST /events/{id}/targets` 创建 script/file 靶机。
4. `POST /events/{id}/teams/import` 导入 2 支队伍（new users）。
5. `POST /events/{id}/preflight` → 200 且所有 checks OK。
6. `POST /events/{id}/transition {"action":"preflight"}` → 200 status preflight。
7. `POST /events/{id}/transition {"action":"ready"}` → 200 status ready。
8. `PATCH /events/{id}/targets/{tid}` 现在返回 409。
9. 查询 `audit_logs`：`event.created`、`event.teams_imported`、`event.status_changed` 至少各一条。

- [ ] **Step 2: 运行确认测试有效**

先临时把 `target.Validate` 中 checker 路径检查注释掉，确认流程测试失败；恢复后 PASS（mutation 验证）。记录输出。

- [ ] **Step 3: 更新 README**

增加：

- M1 功能列表：赛事生命周期、团队导入、靶机/Checker 配置、预检、事件 RBAC。
- API 示例（创建赛事、导入 CSV、预检、transition）。
- CSV 格式与凭据说明。
- `PUBLIC_HOST`/`CHECKER_DIR` 配置说明。
- 已知边界：M1 不创建容器、不产生回合；M2 接 Docker。

- [ ] **Step 4: 全量验证**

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

Expected: 全部 PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/httpapi README.md docs Makefile
git commit -m "test: add M1 end-to-end API flow and docs"
```

---

## M1 Backend Acceptance

- [ ] 平台管理员可创建 draft 赛事；非管理员 403。
- [ ] 非 draft 赛事无法修改设置/靶机；返回 409。
- [ ] 可导入 CSV：新用户获得随机密码，凭据一次性返回；重复队名/超员/跨队用户名冲突整批回滚。
- [ ] 队伍创建/邀请码加入/审批/成员归属校验通过；并发加入同赛事只成功一次。
- [ ] 靶机校验覆盖端口、资源、Flag 交付、Checker 脚本路径穿越、builtin HTTP 配置。
- [ ] 预检报告逐项列出；失败时状态不变；成功后可过渡到 `ready`。
- [ ] 事件级越权测试：非 staff 无法读取/修改赛事、队伍、靶机。
- [ ] 审计包含 `event_id`，能还原创建、导入、状态变更。
- [ ] `go test -p 1 ./... -race`、`make ci` 全绿。

## Spec Coverage（本计划）

| Spec 章节 | 覆盖 |
|---|---|
| 4 生命周期 | 状态机、transition、预检、ready 前置条件 |
| 4.1 开赛向导 | 后端接口（前端在 2B） |
| 7 数据模型 | events/event_staff/teams/team_members/targets/audit.event_id |
| 8.1 靶机 | 仅配置与校验；容器在 2C |
| 9 Checker | 脚本/builtin HTTP 配置校验；执行器在 2C |
| 10 API | 赛事/队伍/靶机/import/preflight/staff |
| 12 安全 | 事件级 RBAC、路径穿越、凭据一次性、审计 |
| 14 测试 | 单测、DB 集成、API 越权、流程测试 |

M2（Docker 编排、Checker 执行、端口池、对账、重置）与 2B（管理端 UI）分别在后续计划。
