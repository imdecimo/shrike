# Shrike M5 反作弊与安全加固 Implementation Plan (Plan 5B)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 补齐 M5 的反作弊告警与安全加固：按规格的三条告警规则只告警不判罚、管理端可见；WS 连接上限、状态回收、Origin 校验与错误信息收紧；验收标准 6/7 有可重复测试与审计复盘文档。

**Architecture:** 新增 `anti_cheat_alerts` 表与 `flag_submissions.ip`，`internal/anticheat` 在提交时评估共享 Flag/IP 聚集、在结算时评估提交量异常；管理端新增告警读取 API 与运维台面板。WS 层增加每用户连接上限、空闲赛事状态回收、`PUBLIC_BASE_URL` Origin 许可，快照错误只回通用码。验收 6/7 用权限矩阵测试与“重置 + 加减分 + 重算”审计复盘测试/文档固化。

**Tech Stack:** Go 1.23、chi v5、pgx v5、sqlc、PostgreSQL 16；React 19、TanStack Query、Tailwind 4。

**Spec:** `docs/superpowers/specs/2026-11-28-shrike-design.md`（§8.4 反作弊、§12 安全、§14.2 验收 6/7、§15 M5）

## Plan Series

| 计划 | 内容 |
|---|---|
| 已完成 M0–M4 | 基座、赛事、编排、回合、实时与大屏、选手端与运维台 |
| 已完成 5A | 审计、导出、备份恢复、doctor、部署文档 |
| **本计划 5B** | 反作弊告警、WS 安全加固、验收 6/7 |
| 5C | Playwright E2E、k6 压测（验收 5） |
| 6 | 演练赛验收（验收 1–4）与交付 |

## Global Constraints

- Go 1.23+；module `github.com/decimo/shrike`；PostgreSQL 16；schema.sql 与迁移同步。
- 反作弊只告警、不自动判罚、不阻断提交；告警内容不包含 Flag 明文或 `flag_hash`。
- 告警去重键为 `(event_id, rule, subject)`；重复命中不产生新行。
- WS 连接上限按“用户/大屏 token + 赛事”计，默认 5；超限返回 429 `too_many_connections`，不升级。
- 空闲赛事状态（无订阅者）从内存 hub 回收；客户端 `since` 大于回收后的 seq 时由现有逻辑回落快照。
- WS Origin 允许 `r.Host` 或 `PUBLIC_BASE_URL` 的 host；其他来源拒绝升级。
- 数据库测试 `TEST_DATABASE_URL` 未设置时 `t.Skip`；`go test -p 1`；一个任务一个 Conventional Commit。

## Review Focus

1. **告警不误伤**：同一 Flag 3 队/10 秒、IP 多队、提交量均值+3σ 三个规则各自触发一次且去重；正常提交不产生告警。测试在 Task 2/3/4。
2. **告警不泄漏**：告警 detail 只有队伍/靶机/次数/IP，不含 Flag；管理端只有该赛事 staff 能读。测试在 Task 1/4。
3. **连接上限**：第 6 条连接被 429 拒绝，断开后名额释放；大屏 token 与登录用户分别计数。测试在 Task 5。
4. **状态回收**：最后一个订阅者关闭后 hub 删除该赛事状态；重连按 `since` 得到快照而不是静默。测试在 Task 5。
5. **审计复盘**：一次“重置 + 加减分 + 重算”能仅凭审计行还原操作者、对象与顺序。测试/文档在 Task 6。

---

### Task 1: 告警表、提交 IP 与查询

**Files:**
- Create: `internal/store/migrations/000006_anticheat.up.sql`
- Create: `internal/store/migrations/000006_anticheat.down.sql`
- Modify: `internal/store/schema.sql`
- Create: `internal/store/queries/anticheat.sql`
- Modify: `internal/store/queries/flag_submissions.sql`
- Generate: `internal/store/db/*.sql.go`
- Modify: `internal/store/storetest/db.go`
- Test: `internal/store/m5b_migrate_test.go`

**Interfaces:**
- Produces: 表 `anti_cheat_alerts`；`flag_submissions.ip`；查询
  `InsertAntiCheatAlert`、`ListAntiCheatAlerts`、`CountDistinctSubmittersForGameboxSince`、
  `CountDistinctTeamsByIPSince`、`ListTeamSubmissionCountsForRound`、`CountApprovedTeamsByEvent`（已有）。
- `InsertFlagSubmissionParams` 增加 `Ip string`。

- [ ] **Step 1: 写迁移测试**

`internal/store/m5b_migrate_test.go`：

```go
package store_test

import (
	"context"
	"testing"

	"github.com/decimo/shrike/internal/store/storetest"
)

func TestM5BAlertsAndSubmissionIP(t *testing.T) {
	pool := storetest.NewDB(t)
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token) VALUES ('m5b','screen-m5b') RETURNING id`,
	).Scan(&eventID); err != nil {
		t.Fatalf("event: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO anti_cheat_alerts (event_id, rule, subject, detail)
		 VALUES ($1,'shared_flag','flag:1:2','{"teams":3}'::jsonb)`, eventID); err != nil {
		t.Fatalf("alert insert: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO anti_cheat_alerts (event_id, rule, subject) VALUES ($1,'shared_flag','flag:1:2')`,
		eventID); err == nil {
		t.Fatalf("duplicate alert should violate UNIQUE")
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO anti_cheat_alerts (event_id, rule, subject) VALUES ($1,'bogus','x')`,
		eventID); err == nil {
		t.Fatalf("invalid rule should violate CHECK")
	}
	var hasIP bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.columns
		 WHERE table_schema='public' AND table_name='flag_submissions' AND column_name='ip')`,
	).Scan(&hasIP); err != nil || !hasIP {
		t.Fatalf("flag_submissions.ip missing: %v", err)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/store -run TestM5B -v
```

Expected: FAIL（表/列不存在）。

- [ ] **Step 3: 迁移**

`internal/store/migrations/000006_anticheat.up.sql`：

```sql
ALTER TABLE flag_submissions ADD COLUMN ip TEXT NOT NULL DEFAULT '';

CREATE TABLE anti_cheat_alerts (
    id         BIGSERIAL PRIMARY KEY,
    event_id   BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    rule       TEXT NOT NULL CHECK (rule IN ('shared_flag','volume_spike','ip_cluster')),
    severity   TEXT NOT NULL DEFAULT 'warning' CHECK (severity IN ('info','warning','critical')),
    subject    TEXT NOT NULL,
    detail     JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (event_id, rule, subject)
);
CREATE INDEX anti_cheat_alerts_event_created_idx ON anti_cheat_alerts (event_id, created_at DESC);
```

`internal/store/migrations/000006_anticheat.down.sql`：

```sql
DROP TABLE IF EXISTS anti_cheat_alerts;
ALTER TABLE flag_submissions DROP COLUMN IF EXISTS ip;
```

- [ ] **Step 4: schema.sql 与清表**

`schema.sql` 的 `flag_submissions` 增加 `ip TEXT NOT NULL DEFAULT ''`，并在末尾追加 `anti_cheat_alerts`（与迁移一致）。

`storetest/db.go` 的 TRUNCATE 列表最前面加入 `anti_cheat_alerts`：

```go
`TRUNCATE anti_cheat_alerts, bulletins, score_adjustments, ...`
```

- [ ] **Step 5: 查询**

`internal/store/queries/anticheat.sql`：

```sql
-- name: InsertAntiCheatAlert :execrows
INSERT INTO anti_cheat_alerts (event_id, rule, severity, subject, detail)
VALUES ($1,$2,$3,$4,$5)
ON CONFLICT (event_id, rule, subject) DO NOTHING;

-- name: ListAntiCheatAlerts :many
SELECT * FROM anti_cheat_alerts
WHERE event_id=$1
ORDER BY created_at DESC, id DESC
LIMIT $2;

-- name: CountDistinctSubmittersForGameboxSince :one
SELECT count(DISTINCT submitter_team_id)::int
FROM flag_submissions
WHERE event_id=$1 AND victim_gamebox_id=$2 AND is_valid AND created_at >= $3;

-- name: CountDistinctTeamsByIPSince :one
SELECT count(DISTINCT submitter_team_id)::int
FROM flag_submissions
WHERE event_id=$1 AND ip=$2 AND is_valid AND created_at >= $3;

-- name: ListTeamSubmissionCountsForRound :many
SELECT submitter_team_id, count(*)::int AS submissions
FROM flag_submissions
WHERE round_id=$1 AND is_valid
GROUP BY submitter_team_id;
```

`flag_submissions.sql` 的 `InsertFlagSubmission` 增加 `ip`：

```sql
-- name: InsertFlagSubmission :one
INSERT INTO flag_submissions
  (event_id, round_id, submitter_team_id, victim_gamebox_id, flag_hash, is_valid, reason, points, ip)
VALUES ($1,$2,$3,$4,$5,true,'',$6,$7)
RETURNING *;
```

- [ ] **Step 6: 生成并测试**

```bash
make generate
go build ./...
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/store -run TestM5B -v
```

Expected: PASS。

- [ ] **Step 7: 提交**

```bash
git add internal/store
git commit -m "feat: add anti-cheat alerts schema and queries"
```

---

### Task 2: 反作弊服务与提交时告警

**Files:**
- Create: `internal/anticheat/anticheat.go`
- Test: `internal/anticheat/anticheat_test.go`
- Modify: `internal/submission/service.go`
- Modify: `internal/httpapi/player.go`
- Modify: `internal/httpapi/handlers.go`（`alerts` 字段）
- Modify: `internal/httpapi/router.go`（`Deps.Alerts`）
- Modify: `cmd/server/main.go`

**Interfaces:**
- `anticheat.New(q *db.Queries, logger *slog.Logger) *Service`
- `(*Service).EvaluateSubmission(ctx, eventID, victimGameboxID int64, roundSeq int32, ip string) error`
- `submission.Service.Submit(ctx, ev, teamID int64, raw, ip string) (Result, error)`
- `httpapi.Deps.Alerts *anticheat.Service`、`Handlers.alerts`（nil-safe）

- [ ] **Step 1: 写服务测试**

`internal/anticheat/anticheat_test.go`：

```go
package anticheat

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"

	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

type env struct {
	q       *db.Queries
	svc     *Service
	eventID int64
	roundID int64
	boxID   int64
	teams   []int64
}

func newEnv(t *testing.T) env {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status) VALUES ('ac','screen-ac','running') RETURNING id`,
	).Scan(&eventID); err != nil {
		t.Fatalf("event: %v", err)
	}
	var roundID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at)
		 VALUES ($1,1,'running',now(),now()+interval '5 minutes') RETURNING id`, eventID).Scan(&roundID); err != nil {
		t.Fatalf("round: %v", err)
	}
	var targetID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id,name,image,internal_port) VALUES ($1,'web','img',80) RETURNING id`,
		eventID).Scan(&targetID); err != nil {
		t.Fatalf("target: %v", err)
	}
	teams := make([]int64, 0, 3)
	for _, name := range []string{"Blue", "Red", "Green"} {
		var id int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,$2,$3,'approved') RETURNING id`,
			eventID, name, "inv-"+name).Scan(&id); err != nil {
			t.Fatalf("team: %v", err)
		}
		teams = append(teams, id)
	}
	var boxID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO gameboxes (event_id,team_id,target_id,status) VALUES ($1,$2,$3,'running') RETURNING id`,
		eventID, teams[1], targetID).Scan(&boxID); err != nil {
		t.Fatalf("gamebox: %v", err)
	}
	return env{q: q, svc: New(q, slog.New(slog.NewTextHandler(io.Discard, nil))),
		eventID: eventID, roundID: roundID, boxID: boxID, teams: teams}
}

func (e env) submit(t *testing.T, teamID int64, ip string) {
	t.Helper()
	if _, err := e.q.InsertFlagSubmission(context.Background(), db.InsertFlagSubmissionParams{
		EventID: e.eventID, RoundID: e.roundID, SubmitterTeamID: teamID,
		VictimGameboxID: e.boxID, FlagHash: []byte{1, 2}, Points: 10, Ip: ip,
	}); err != nil {
		t.Fatalf("submission: %v", err)
	}
}

func alertCount(t *testing.T, e env, rule string) int {
	t.Helper()
	rows, err := e.q.ListAntiCheatAlerts(context.Background(), db.ListAntiCheatAlertsParams{EventID: e.eventID, Limit: 50})
	if err != nil {
		t.Fatalf("alerts: %v", err)
	}
	n := 0
	for _, row := range rows {
		if row.Rule == rule {
			n++
		}
	}
	return n
}

func TestSharedFlagAlertNeedsThreeTeams(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.submit(t, e.teams[0], "10.0.0.1")
	e.submit(t, e.teams[2], "10.0.0.2")
	if err := e.svc.EvaluateSubmission(ctx, e.eventID, e.boxID, 1, "10.0.0.3"); err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if n := alertCount(t, e, "shared_flag"); n != 0 {
		t.Fatalf("2 teams should not alert, got %d", n)
	}
	e.submit(t, e.teams[2], "10.0.0.3")
	if err := e.svc.EvaluateSubmission(ctx, e.eventID, e.boxID, 1, "10.0.0.3"); err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if n := alertCount(t, e, "shared_flag"); n != 1 {
		t.Fatalf("3 teams should alert once, got %d", n)
	}
	// 重复评估不产生第二行。
	_ = e.svc.EvaluateSubmission(ctx, e.eventID, e.boxID, 1, "10.0.0.3")
	if n := alertCount(t, e, "shared_flag"); n != 1 {
		t.Fatalf("dedupe failed, got %d", n)
	}
}

func TestIPClusterAlert(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.submit(t, e.teams[0], "203.0.113.9")
	e.submit(t, e.teams[1], "203.0.113.9")
	if err := e.svc.EvaluateSubmission(ctx, e.eventID, e.boxID, 1, "203.0.113.9"); err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if n := alertCount(t, e, "ip_cluster"); n != 1 {
		t.Fatalf("ip cluster = %d", n)
	}
}

func TestThreshold(t *testing.T) {
	mean, sd, limit := threshold([]int{1, 1, 1, 10})
	if mean != 3.25 || sd <= 0 || limit <= 10 {
		t.Fatalf("mean=%v sd=%v limit=%v", mean, sd, limit)
	}
	if _, _, limit := threshold([]int{5}); limit != 0 {
		t.Fatalf("single team should not set a threshold: %v", limit)
	}
}
```



- [ ] **Step 2: 运行测试确认失败**

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/anticheat -v
```

Expected: FAIL（包不存在）。

- [ ] **Step 3: 实现服务**

`internal/anticheat/anticheat.go`：

```go
// Package anticheat evaluates the spec's alert-only anti-cheat rules. It never
// blocks a submission and never stores flag material.
package anticheat

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/decimo/shrike/internal/store/db"
)

type Service struct {
	q   *db.Queries
	log *slog.Logger
}

func New(q *db.Queries, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{q: q, log: logger}
}

type alertDetail struct {
	Teams int `json:"teams"`
}

func (s *Service) insert(ctx context.Context, eventID int64, rule, subject string, detail any) error {
	raw, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	rows, err := s.q.InsertAntiCheatAlert(ctx, db.InsertAntiCheatAlertParams{
		EventID: eventID, Rule: rule, Severity: "warning", Subject: subject, Detail: raw,
	})
	if err != nil {
		return err
	}
	if rows > 0 {
		s.log.Warn("anti-cheat alert", "event_id", eventID, "rule", rule, "subject", subject)
	}
	return nil
}

// EvaluateSubmission checks the two submission-time rules:
//   - the same victim gamebox's flag was captured by >=3 distinct teams in 10s;
//   - the submitting IP has been used by >=2 distinct teams in 30m.
func (s *Service) EvaluateSubmission(ctx context.Context, eventID, victimGameboxID int64, roundSeq int32, ip string) error {
	now := time.Now()
	since := now.Add(-10 * time.Second)
	count, err := s.q.CountDistinctSubmittersForGameboxSince(ctx, db.CountDistinctSubmittersForGameboxSinceParams{
		EventID: eventID, VictimGameboxID: victimGameboxID, CreatedAt: pgtypeTime(since),
	})
	if err != nil {
		return err
	}
	if count >= 3 {
		subject := fmt.Sprintf("flag:%d:%d", roundSeq, victimGameboxID)
		if err := s.insert(ctx, eventID, "shared_flag", subject, alertDetail{Teams: int(count)}); err != nil {
			return err
		}
	}
	if ip == "" {
		return nil
	}
	since = now.Add(-30 * time.Minute)
	teams, err := s.q.CountDistinctTeamsByIPSince(ctx, db.CountDistinctTeamsByIPSinceParams{
		EventID: eventID, Ip: ip, CreatedAt: pgtypeTime(since),
	})
	if err != nil {
		return err
	}
	if teams >= 2 {
		return s.insert(ctx, eventID, "ip_cluster",
			"ip:"+ip, map[string]any{"teams": teams, "ip": ip})
	}
	return nil
}

// threshold returns mean, population stddev and mean+3σ for the counts. Fewer
// than three teams cannot establish a population, so the limit is 0.
func threshold(counts []int) (mean, sd, limit float64) {
	if len(counts) < 3 {
		return 0, 0, 0
	}
	for _, n := range counts {
		mean += float64(n)
	}
	mean /= float64(len(counts))
	for _, n := range counts {
		sd += (float64(n) - mean) * (float64(n) - mean)
	}
	sd = math.Sqrt(sd / float64(len(counts)))
	return mean, sd, mean + 3*sd
}

// EvaluateRound flags teams whose valid submission count in the round exceeds
// mean+3σ. It is called once per settle, after persistence.
func (s *Service) EvaluateRound(ctx context.Context, eventID, roundID int64) error {
	rows, err := s.q.ListTeamSubmissionCountsForRound(ctx, roundID)
	if err != nil {
		return err
	}
	counts := make([]int, 0, len(rows))
	for _, row := range rows {
		counts = append(counts, int(row.Submissions))
	}
	_, _, limit := threshold(counts)
	if limit <= 0 {
		return nil
	}
	for _, row := range rows {
		if float64(row.Submissions) <= limit {
			continue
		}
		subject := fmt.Sprintf("volume:%d:%d", roundID, row.SubmitterTeamID)
		if err := s.insert(ctx, eventID, "volume_spike", subject, map[string]any{
			"submissions": row.Submissions,
			"limit":       limit,
		}); err != nil {
			return err
		}
	}
	return nil
}
```

（`pgtypeTime` 是 3 行 helper：`func pgtypeTime(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }`，import `github.com/jackc/pgx/v5/pgtype`。）

- [ ] **Step 4: 提交时接入**

`submission.Service.Submit` 增加 `ip string` 参数，`InsertFlagSubmissionParams` 传 `Ip: ip`。

`internal/httpapi/player.go`：

```go
	res, err := h.submissions.Submit(r.Context(), ev, team.ID, req.Flag, h.clientIP(r))
```

并在成功分支写入告警：

```go
	default:
		if h.alerts != nil {
			if err := h.alerts.EvaluateSubmission(r.Context(), ev.ID, res.VictimGameboxID, res.RoundSeq, h.clientIP(r)); err != nil {
				h.log.Warn("anti-cheat evaluate failed", "event_id", ev.ID, "error", err)
			}
		}
		...
```

`submission.Result` 增加 `VictimGameboxID int64`（取 `gb.ID`）。`batchSubmissionResult` 增加 `victimID int64` 字段（`json:"-"`），accept 分支记录 `res.VictimGameboxID`；批量循环结束后对每个 accepted 结果调用 `EvaluateSubmission`。

`Handlers`/`Deps` 增加 `alerts *anticheat.Service`；`cmd/server/main.go` 构造 `anticheat.New(queries, logger)` 并传给 `round.Config`（Task 3）与 `httpapi.Deps`。

- [ ] **Step 5: 运行测试**

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/anticheat ./internal/submission ./internal/httpapi -v
```

Expected: 新测试 PASS；既有提交测试随签名更新。

- [ ] **Step 6: 提交**

```bash
git add internal cmd
git commit -m "feat: evaluate anti-cheat alerts on submission"
```

---

### Task 3: 结算时提交量告警

**Files:**
- Modify: `internal/round/engine.go`（`Config.Alerts`）
- Modify: `internal/round/settle.go`
- Test: `internal/round/alerts_test.go`
- Modify: `cmd/server/main.go`

**Interfaces:**
- `round.Config.Alerts *anticheat.Service`（nil-safe）
- `(*Engine).evaluateAlerts(ctx, eventID, roundID int64)`：调用 `EvaluateRound`，失败只记日志。

- [ ] **Step 1: 写测试**

`internal/round/alerts_test.go`：

```go
package round

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"

	"github.com/decimo/shrike/internal/anticheat"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func TestEvaluateAlertsFlagsVolumeSpike(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	var eventID, roundID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status) VALUES ('r','screen-r','running') RETURNING id`).Scan(&eventID); err != nil {
		t.Fatalf("event: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at)
		 VALUES ($1,1,'running',now(),now()+interval '5 minutes') RETURNING id`, eventID).Scan(&roundID); err != nil {
		t.Fatalf("round: %v", err)
	}
	targets := make([]int64, 0, 4)
	for i := 0; i < 4; i++ {
		var id int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO targets (event_id,name,image,internal_port) VALUES ($1,$2,'img',80) RETURNING id`,
			eventID, fmt.Sprintf("web%d", i)).Scan(&id); err != nil {
			t.Fatalf("target: %v", err)
		}
		targets = append(targets, id)
	}
	teams := make([]int64, 0, 11)
	for i := 0; i < 11; i++ {
		var id int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,$2,$3,'approved') RETURNING id`,
			eventID, fmt.Sprintf("T%d", i), fmt.Sprintf("inv-t%d", i)).Scan(&id); err != nil {
			t.Fatalf("team: %v", err)
		}
		teams = append(teams, id)
	}
	// 11 teams × 4 targets = 44 boxes. The unique index forbids the same team
	// submitting the same victim box twice in one round, so the "volume" team
	// needs 30 distinct victim boxes.
	boxes := make([][]int64, len(teams))
	for i, teamID := range teams {
		boxes[i] = make([]int64, len(targets))
		for k, targetID := range targets {
			var boxID int64
			if err := pool.QueryRow(ctx,
				`INSERT INTO gameboxes (event_id,team_id,target_id,status) VALUES ($1,$2,$3,'running') RETURNING id`,
				eventID, teamID, targetID).Scan(&boxID); err != nil {
				t.Fatalf("gamebox: %v", err)
			}
			boxes[i][k] = boxID
		}
	}
	extreme := teams[10]
	// 10 teams with 1 valid submission each.
	for i := 0; i < 10; i++ {
		if _, err := q.InsertFlagSubmission(ctx, db.InsertFlagSubmissionParams{
			EventID: eventID, RoundID: roundID, SubmitterTeamID: teams[i],
			VictimGameboxID: boxes[1][0], FlagHash: []byte{0, byte(i)}, Points: 1,
		}); err != nil {
			t.Fatalf("body submission: %v", err)
		}
	}
	// The extreme team submits to 30 distinct boxes it does not own.
	written := 0
	for i := 0; i < 10 && written < 30; i++ {
		for k := 0; k < len(targets) && written < 30; k++ {
			if _, err := q.InsertFlagSubmission(ctx, db.InsertFlagSubmissionParams{
				EventID: eventID, RoundID: roundID, SubmitterTeamID: extreme,
				VictimGameboxID: boxes[i][k], FlagHash: []byte{1, byte(written)}, Points: 1,
			}); err != nil {
				t.Fatalf("extreme submission: %v", err)
			}
			written++
		}
	}
	// counts: 10×1 + 30 → mean 3.64, σ 8.34, limit ≈ 28.65; only the extreme
	// team is above the limit.
	engine := New(Config{Pool: pool, Alerts: anticheat.New(q, slog.New(slog.NewTextHandler(io.Discard, nil)))})
	engine.evaluateAlerts(ctx, eventID, roundID)
	alerts, err := q.ListAntiCheatAlerts(ctx, db.ListAntiCheatAlertsParams{EventID: eventID, Limit: 10})
	if err != nil {
		t.Fatalf("alerts: %v", err)
	}
	wantSubject := fmt.Sprintf("volume:%d:%d", roundID, extreme)
	if len(alerts) != 1 || alerts[0].Rule != "volume_spike" || alerts[0].Subject != wantSubject {
		t.Fatalf("alerts = %+v, want subject %s", alerts, wantSubject)
	}
}
```

（`InsertFlagSubmissionParams` 的 `Ip` 省略即默认空串；如果生成字段是必需值，显式传 `Ip: ""`。）

- [ ] **Step 2: 运行测试确认失败**

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/round -run TestEvaluateAlerts -v
```

Expected: FAIL（`Config.Alerts` 不存在）。

- [ ] **Step 3: 接入**

`internal/round/engine.go`：

```go
type Config struct {
	...
	Alerts *anticheat.Service
}
type Engine struct {
	...
	alerts *anticheat.Service
}
// New 设置 alerts: cfg.Alerts
```

`internal/round/settle.go` 在 `persistSnapshots` 成功后：

```go
	e.evaluateAlerts(ctx, p.EventID, roundRow.ID)
```

新增：

```go
func (e *Engine) evaluateAlerts(ctx context.Context, eventID, roundID int64) {
	if e.alerts == nil {
		return
	}
	if err := e.alerts.EvaluateRound(ctx, eventID, roundID); err != nil {
		e.log.Warn("anti-cheat round evaluation failed", "event_id", eventID, "round_id", roundID, "error", err)
	}
}
```

`cmd/server/main.go`：构造 `anticheatService := anticheat.New(queries, logger)`，传给 `round.Config{Alerts: anticheatService}` 与 `httpapi.Deps{Alerts: anticheatService}`。

- [ ] **Step 4: 运行测试**

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/round ./internal/anticheat -v
```

Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal cmd
git commit -m "feat: flag submission volume spikes at settle"
```

---

### Task 4: 告警 API 与运维台面板

**Files:**
- Create: `internal/httpapi/alerts.go`
- Test: `internal/httpapi/alerts_test.go`
- Modify: `internal/httpapi/router.go`
- Modify: `web/src/lib/types.ts`
- Modify: `web/src/lib/console.ts`
- Create: `web/src/pages/admin/AlertsPanel.tsx`
- Test: `web/src/pages/admin/AlertsPanel.test.tsx`
- Modify: `web/src/pages/admin/EventLivePage.tsx`
- Modify: `web/src/pages/admin/EventLivePage.test.tsx`

**Interfaces:**
- `GET /api/admin/events/:id/alerts?limit=` → `{alerts: AlertView[]}`（staff）
- `AlertView{id,event_id,rule,severity,subject,detail,created_at}`
- `consoleApi.alerts(eventId, limit?)`；`AlertsPanel({eventId})` 10s 轮询。

- [ ] **Step 1: 写后端测试**

`internal/httpapi/alerts_test.go`：

```go
package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestAlertsReadScopedToStaff(t *testing.T) {
	env := newAuditEnv(t)
	ctx := context.Background()
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO anti_cheat_alerts (event_id,rule,severity,subject,detail)
		 VALUES ($1,'shared_flag','warning','flag:1:2','{"teams":3}')`, env.eventID); err != nil {
		t.Fatalf("alert: %v", err)
	}
	path := "/api/admin/events/" + itoa(env.eventID) + "/alerts"
	rec := env.get(t, path, env.refToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("referee alerts = %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Alerts []alertView `json:"alerts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Alerts) != 1 || body.Alerts[0].Rule != "shared_flag" {
		t.Fatalf("alerts = %+v", body.Alerts)
	}
	if rec := env.get(t, path, env.playerTok); rec.Code != http.StatusForbidden {
		t.Fatalf("player alerts = %d, want 403", rec.Code)
	}
	if rec := env.get(t, path+"?limit=0", env.refToken); rec.Code != http.StatusBadRequest {
		t.Fatalf("limit=0 = %d, want 400", rec.Code)
	}
}
```

- [ ] **Step 2: 运行确认失败**

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run TestAlerts -v
```

Expected: FAIL（路由 404 / `alertView` 未定义）。

- [ ] **Step 3: 实现 API**

`internal/httpapi/alerts.go`：

```go
package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

type alertView struct {
	ID        int64           `json:"id"`
	EventID   int64           `json:"event_id"`
	Rule      string          `json:"rule"`
	Severity  string          `json:"severity"`
	Subject   string          `json:"subject"`
	Detail    json.RawMessage `json:"detail"`
	CreatedAt time.Time       `json:"created_at"`
}

func (h *Handlers) listAlerts(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 200 {
			writeError(w, http.StatusBadRequest, "bad_limit", "limit 需在 1–200")
			return
		}
		limit = n
	}
	rows, err := h.q.ListAntiCheatAlerts(r.Context(), db.ListAntiCheatAlertsParams{EventID: id, Limit: int32(limit)})
	if err != nil {
		h.log.Error("list anti-cheat alerts failed", "event_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]alertView, 0, len(rows))
	for _, row := range rows {
		out = append(out, alertView{
			ID: row.ID, EventID: row.EventID, Rule: row.Rule, Severity: row.Severity,
			Subject: row.Subject, Detail: json.RawMessage(row.Detail), CreatedAt: row.CreatedAt.Time,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"alerts": out})
}
```

（imports 加 `internal/store/db`。）

路由 `/admin` 组内：

```go
			r.Get("/events/{id}/alerts", h.requireSession(h.listAlerts))
```

- [ ] **Step 4: 前端类型与面板**

`types.ts`：

```ts
export type AlertView = {
  id: number
  event_id: number
  rule: 'shared_flag' | 'volume_spike' | 'ip_cluster'
  severity: 'info' | 'warning' | 'critical'
  subject: string
  detail: Record<string, unknown>
  created_at: string
}
```

`console.ts`：

```ts
  alerts: (eventId: number, limit = 50) =>
    api<{ alerts: AlertView[] }>(`/admin/events/${eventId}/alerts?limit=${limit}`),
```

`AlertsPanel.tsx`：

```tsx
import { useQuery } from '@tanstack/react-query'
import { Badge } from '@/components/ui/badge'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { consoleApi } from '@/lib/console'

const ruleLabels: Record<string, string> = {
  shared_flag: '共享 Flag',
  volume_spike: '提交量异常',
  ip_cluster: 'IP 聚集',
}

export function AlertsPanel({ eventId }: { eventId: number }) {
  const query = useQuery({
    queryKey: ['console-alerts', eventId],
    queryFn: () => consoleApi.alerts(eventId, 50),
    refetchInterval: 10_000,
    retry: false,
  })
  const alerts = query.data?.alerts ?? []
  return (
    <Card>
      <CardHeader><CardTitle>反作弊告警</CardTitle></CardHeader>
      <CardContent className="space-y-2">
        {query.isError ? <p className="text-sm text-red-400">告警加载失败。</p> : null}
        {alerts.map((item) => (
          <div key={item.id} className="rounded-lg border border-white/10 p-2 text-sm">
            <div className="flex items-center justify-between gap-2">
              <span>{ruleLabels[item.rule] ?? item.rule} · {item.subject}</span>
              <Badge variant={item.severity === 'critical' ? 'warning' : 'muted'}>{item.severity}</Badge>
            </div>
            <p className="mt-1 truncate text-xs text-slate-500" title={JSON.stringify(item.detail)}>
              {JSON.stringify(item.detail)}
            </p>
          </div>
        ))}
        {alerts.length === 0 && !query.isLoading ? (
          <p className="text-sm text-slate-500">暂无告警。</p>
        ) : null}
      </CardContent>
    </Card>
  )
}
```

`EventLivePage.tsx`：引入 `AlertsPanel`，在公告面板前渲染：

```tsx
      <AlertsPanel eventId={id} />
```

- [ ] **Step 5: 前端测试**

`AlertsPanel.test.tsx`：mock `consoleApi.alerts` 返回一条 shared_flag，断言规则中文与 subject；空列表显示「暂无告警」。`afterEach(cleanup)`。

`EventLivePage.test.tsx`：mock factory 增加 `alerts: vi.fn()`，`beforeEach` 返回空数组，断言 10s 轮询不是测试目标（不等待）；确保既有用例仍绿。

- [ ] **Step 6: 运行测试**

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run TestAlerts -v
pnpm -C web test -- AlertsPanel EventLivePage
pnpm -C web build
```

Expected: PASS。

- [ ] **Step 7: 提交**

```bash
git add internal web/src
git commit -m "feat: expose anti-cheat alerts in the console"
```

---

### Task 5: WebSocket 连接上限、状态回收与 Origin 收紧

**Files:**
- Create: `internal/httpapi/wsconn.go`
- Test: `internal/httpapi/wsconn_test.go`
- Modify: `internal/httpapi/ws.go`
- Modify: `internal/httpapi/handlers.go`
- Modify: `internal/realtime/hub.go`
- Test: `internal/realtime/hub_test.go`
- Test: `internal/httpapi/ws_test.go`

**Interfaces:**
- `newConnTracker()`、`(*connTracker).acquire(key string, max int) bool`、`(*connTracker).release(key)`
- `originAllowed(r *http.Request, publicBaseURL string) bool`
- Hub：最后一个订阅者 `Close` 后删除该赛事状态。
- 超限：429 `too_many_connections`；快照失败帧 `data: "snapshot_unavailable"`。

- [ ] **Step 1: 写单元测试**

`internal/httpapi/wsconn_test.go`：

```go
package httpapi

import (
	"net/http"
	"testing"
)

func TestConnTrackerCap(t *testing.T) {
	tr := newConnTracker()
	for i := 0; i < 5; i++ {
		if !tr.acquire("user:1:7", 5) {
			t.Fatalf("acquire %d failed", i)
		}
	}
	if tr.acquire("user:1:7", 5) {
		t.Fatalf("6th acquire should fail")
	}
	tr.release("user:1:7")
	if !tr.acquire("user:1:7", 5) {
		t.Fatalf("after release acquire should pass")
	}
	if !tr.acquire("screen:tok:7", 5) {
		t.Fatalf("different key must not share the cap")
	}
}

func TestOriginAllowed(t *testing.T) {
	req := func(origin string) *http.Request {
		r, _ := http.NewRequest("GET", "http://ctf.example/ws", nil)
		r.Host = "ctf.example"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		return r
	}
	cases := []struct {
		origin string
		base   string
		want   bool
	}{
		{"", "", true},
		{"https://ctf.example", "", true},
		{"https://evil.example", "", false},
		{"https://public.example", "https://public.example", true},
		{"https://public.example:8443", "https://public.example", false},
	}
	for _, c := range cases {
		if got := originAllowed(req(c.origin), c.base); got != c.want {
			t.Fatalf("origin=%q base=%q got=%v want=%v", c.origin, c.base, got, c.want)
		}
	}
}
```

`internal/realtime/hub_test.go` 追加：

```go
func TestHubDropsIdleEventState(t *testing.T) {
	h := New(4, 4)
	sub, _, _, err := h.Subscribe(context.Background(), 9, []string{"round"}, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	sub.Close()
	h.mu.Lock()
	_, exists := h.states[9]
	h.mu.Unlock()
	if exists {
		t.Fatalf("idle event state was not reclaimed")
	}
}
```

`internal/httpapi/ws_test.go` 追加连接上限用例：

```go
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
}
```

- [ ] **Step 2: 运行确认失败**

```bash
go test ./internal/realtime -run TestHubDropsIdle
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run 'TestConnTracker|TestOriginAllowed|TestWSConnectionCap' -v
```

Expected: FAIL（符号/行为不存在）。

- [ ] **Step 3: 实现 tracker 与 Origin**

`internal/httpapi/wsconn.go`：

```go
package httpapi

import (
	"net/http"
	"net/url"
	"sync"
)

type connTracker struct {
	mu     sync.Mutex
	counts map[string]int
}

func newConnTracker() *connTracker {
	return &connTracker{counts: map[string]int{}}
}

func (t *connTracker) acquire(key string, max int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.counts[key] >= max {
		return false
	}
	t.counts[key]++
	return true
}

func (t *connTracker) release(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.counts[key] <= 1 {
		delete(t.counts, key)
		return
	}
	t.counts[key]--
}

func originAllowed(r *http.Request, publicBaseURL string) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if u.Host == r.Host {
		return true
	}
	if publicBaseURL == "" {
		return false
	}
	base, err := url.Parse(publicBaseURL)
	if err != nil {
		return false
	}
	return base.Host == u.Host
}
```

- [ ] **Step 4: ws 接入**

`Handlers` 增加 `wsConns *connTracker`，`newHandlers` 初始化。

`ws.go`：

1. 认证后计算 key 并占名额：

```go
	key := ""
	if token := r.URL.Query().Get("token"); token != "" {
		key = "screen:" + token + ":" + strconv.FormatInt(eventID, 10)
	} else {
		su, _ := sessionFrom(r.Context())
		key = "user:" + strconv.FormatInt(su.UserID, 10) + ":" + strconv.FormatInt(eventID, 10)
	}
	if !h.wsConns.acquire(key, wsMaxConnections) {
		writeError(w, http.StatusTooManyRequests, "too_many_connections", "该账号的连接数已达上限")
		return
	}
	defer h.wsConns.release(key)
```

（`const wsMaxConnections = 5`。）

2. Origin 预检（升级前）：

```go
	if !originAllowed(r, h.cfg.PublicBaseURL) {
		writeError(w, http.StatusForbidden, "bad_origin", "来源不被允许")
		return
	}
```

Upgrader 改为 `CheckOrigin: func(*http.Request) bool { return true }`（已显式检查）。

3. 快照错误不回内部文本：

```go
			if err != nil {
				h.log.Warn("snapshot failed", "event_id", eventID, "topic", topic, "error", err)
				_ = write(wsMessage{Type: "error", Topic: topic, Data: "snapshot_unavailable", At: time.Now().UTC()})
				continue
			}
```

- [ ] **Step 5: Hub 回收**

`Subscriber.Close`：

```go
	if st := s.hub.states[s.eventID]; st != nil {
		delete(st.subs, s)
		if len(st.subs) == 0 {
			delete(s.hub.states, s.eventID)
		}
	}
```

注意：`Publish` 与 `Close` 都持同一把锁；删除后新的 `Publish` 会重建状态并从 seq 1 开始，客户端 `since` 过大时按现有 `since > seq` 规则得到快照。

- [ ] **Step 6: 运行测试**

```bash
go test ./internal/realtime -v
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run 'TestWS|TestConnTracker|TestOriginAllowed' -v
```

Expected: PASS。

- [ ] **Step 7: 提交**

```bash
git add internal
git commit -m "fix: cap websocket connections and reclaim idle state"
```

---

### Task 6: 验收 6/7（权限矩阵与审计复盘）

**Files:**
- Create: `internal/httpapi/security_matrix_test.go`
- Test: `internal/httpapi/audit_replay_test.go`
- Create: `docs/audit-replay.md`
- Modify: `README.md`（链接）

**Interfaces:**
- Consumes: 现有 admin/export/audit/alerts/gameboxes 端点、`gamebox.NewFake`、`event_staff`。

- [ ] **Step 1: 写权限矩阵测试**

`internal/httpapi/security_matrix_test.go`：

```go
package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func TestSecurityMatrix(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})
	ctx := context.Background()
	event := func(name, token string) int64 {
		var id int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO events (name,screen_token,status) VALUES ($1,$2,'paused') RETURNING id`,
			name, token).Scan(&id); err != nil {
			t.Fatalf("event: %v", err)
		}
		return id
	}
	a := event("A", "screen-a")
	b := event("B", "screen-b")
	staff := func(eventID int64, role, name string) string {
		token, _, userID := newTestUserSession(t, pool, q, name, "user")
		if _, err := pool.Exec(ctx,
			`INSERT INTO event_staff (event_id,user_id,role) VALUES ($1,$2,$3)`, eventID, userID, role); err != nil {
			t.Fatalf("staff: %v", err)
		}
		return token
	}
	refA := staff(a, "referee", "ref-a")
	adminA := staff(a, "admin", "admin-a")
	refB := staff(b, "referee", "ref-b")
	playerTok, _, _ := newTestUserSession(t, pool, q, "player", "user")

	paths := []string{
		"/api/admin/events/" + itoa(a) + "/audit",
		"/api/admin/events/" + itoa(a) + "/alerts",
		"/api/admin/events/" + itoa(a) + "/export/scores.csv",
		"/api/admin/events/" + itoa(a) + "/export/submissions.csv",
		"/api/admin/events/" + itoa(a) + "/export/audit.csv",
	}
	allowed := []string{refA, adminA}
	denied := []string{playerTok, refB}
	for _, path := range paths {
		for _, token := range allowed {
			req, _ := http.NewRequest(http.MethodGet, path, nil)
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s as staff = %d: %s", path, rec.Code, rec.Body.String())
			}
		}
		for _, token := range denied {
			req, _ := http.NewRequest(http.MethodGet, path, nil)
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s as outsider = %d, want 403", path, rec.Code)
			}
		}
	}
}
```

（imports 需要 `net/http/httptest`。）

- [ ] **Step 2: 写审计复盘测试**

`internal/httpapi/audit_replay_test.go`：

```go
package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/round"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func TestAuditReplayResetAdjustRecompute(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	fake := gamebox.NewFake()
	svc := gamebox.NewService(gamebox.ServiceConfig{
		Pool: pool, Runtime: fake, Ports: gamebox.PortPool{Start: 19700, End: 19710},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	engine := round.New(round.Config{Pool: pool, Gameboxes: svc, CheckerDir: t.TempDir(), PublicHost: "127.0.0.1"})
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q, Gameboxes: svc, Rounds: engine})
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status) VALUES ('replay','screen-rp','paused') RETURNING id`,
	).Scan(&eventID); err != nil {
		t.Fatalf("event: %v", err)
	}
	adminTok, adminCSRF, adminID := newTestUserSession(t, pool, q, "root-rp", "platform_admin")
	var teamID, targetID, roundID, gameboxID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','inv-rp','approved') RETURNING id`,
		eventID).Scan(&teamID); err != nil {
		t.Fatalf("team: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id,name,image,internal_port) VALUES ($1,'web','img',80) RETURNING id`,
		eventID).Scan(&targetID); err != nil {
		t.Fatalf("target: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at)
		 VALUES ($1,1,'settled',now()-interval '10 minutes',now()-interval '5 minutes') RETURNING id`,
		eventID).Scan(&roundID); err != nil {
		t.Fatalf("round: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO gameboxes (event_id,team_id,target_id,status) VALUES ($1,$2,$3,'running') RETURNING id`,
		eventID, teamID, targetID).Scan(&gameboxID); err != nil {
		t.Fatalf("gamebox: %v", err)
	}

	rec := postJSONCSRF(t, h, "/api/admin/gameboxes/"+itoa(gameboxID)+"/reset", adminTok, adminCSRF, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("reset = %d: %s", rec.Code, rec.Body.String())
	}
	rec = postJSONCSRF(t, h, "/api/admin/score-adjustments", adminTok, adminCSRF, map[string]any{
		"event_id": eventID, "team_id": teamID, "round_id": roundID, "points": 5, "reason": "复盘",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("adjust = %d: %s", rec.Code, rec.Body.String())
	}
	rec = postJSONCSRF(t, h, "/api/admin/events/"+itoa(eventID)+"/rounds/1/recompute", adminTok, adminCSRF, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("recompute = %d: %s", rec.Code, rec.Body.String())
	}

	req, _ := http.NewRequest(http.MethodGet, "/api/admin/audit?event_id="+itoa(eventID), nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: adminTok})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body struct {
		Entries []auditEntryView `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	actions := make([]string, 0, len(body.Entries))
	for _, entry := range body.Entries {
		actions = append(actions, entry.Action)
	}
	for _, want := range []string{"gamebox.reset_requested", "score.adjusted", "round.recomputed"} {
		found := false
		for _, action := range actions {
			if action == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing %s in %v", want, actions)
		}
	}
	for _, entry := range body.Entries {
		if entry.ActorUserID == nil || *entry.ActorUserID != adminID {
			t.Fatalf("entry without actor: %+v", entry)
		}
	}
}
```

- [ ] **Step 3: 运行测试确认失败**

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run 'TestSecurityMatrix|TestAuditReplay' -v
```

Expected: 若现有权限/审计已正确则可能直接 PASS；若失败，按失败点修实现或测试夹具。

- [ ] **Step 4: 写审计复盘文档**

`docs/audit-replay.md`：

```markdown
# 审计复盘

目标：仅凭 `audit_logs` 还原一次“重置 + 加减分 + 重算”。

1. 打开赛事详情「审计」页签，或用 API：
   `GET /api/admin/audit?event_id=<id>&limit=200`
2. 依次找到（时间倒序）：
   - `gamebox.reset_requested`：`detail.gamebox_id`、`detail.self=false`、操作者；
   - `score.adjusted`：`detail.team_id`、`detail.round_id`、`detail.points`、`detail.reason`；
   - `round.recomputed`：`detail.from_seq`、`detail.rounds`。
3. 对照 `score_adjustments` 与 `score_snapshots` 复核结果；导出审计 CSV 作为附件。
4. 若顺序或操作者不符，按 `created_at`、`actor_user_id`、`ip` 追溯。
```

README 在 M5 章节加一行：`审计复盘步骤见 [docs/audit-replay.md](docs/audit-replay.md)。`

- [ ] **Step 5: 运行测试**

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run 'TestSecurityMatrix|TestAuditReplay' -v
```

Expected: PASS。

- [ ] **Step 6: 提交**

```bash
git add internal/httpapi docs/audit-replay.md README.md
git commit -m "test: cover security matrix and audit replay"
```

---

### Task 7: 安全文档与验收

**Files:**
- Create: `docs/security.md`
- Modify: `README.md`
- Test: 全量回归

- [ ] **Step 1: 写安全文档**

`docs/security.md`：

```markdown
# 安全与反作弊

## 反作弊告警（只告警，不判罚）

| 规则 | 触发条件 | subject |
|---|---|---|
| `shared_flag` | 同一靶机 Flag 在 10 秒内被 ≥3 支队伍提交 | `flag:<round_seq>:<gamebox_id>` |
| `ip_cluster` | 同一 IP 在 30 分钟内被 ≥2 支队伍提交 | `ip:<ip>` |
| `volume_spike` | 单队回合提交量 > 均值 + 3σ（结算时评估） | `volume:<round_id>:<team_id>` |

- 告警写入 `anti_cheat_alerts`，按 `(event_id, rule, subject)` 去重；管理端运维台「反作弊告警」面板每 10 秒刷新。
- `detail` 只含队伍数、提交数、IP 等，不含 Flag 明文或哈希。
- 告警不改变提交结果，也不自动加减分。

## WebSocket

- 每“用户或大屏 token + 赛事”最多 5 条连接，超限返回 429 `too_many_connections`。
- Origin 必须等于请求 Host 或 `PUBLIC_BASE_URL` 的 host。
- 赛事无订阅者后内存状态回收；客户端重连按 `since` 得到快照。
- 快照失败只回 `snapshot_unavailable`，内部错误写服务日志。

## 已知边界

- 反作弊规则是启发式告警，误报由 Staff 人工判断；不做自动封禁。
- 共享 Flag 规则依赖“10 秒窗口内已写入的提交”，极端并发下可能迟到一次评估。
- 单实例内存 hub 与连接计数；多副本部署不在 v1 范围。
```

- [ ] **Step 2: README**

在 M5 章节后追加：

```markdown
### M5 安全与反作弊（Plan 5B）

- 反作弊只告警：共享 Flag、IP 聚集、提交量异常，管理端运维台可见。
- WS 每用户/token 每赛事最多 5 条连接；Origin 允许 `PUBLIC_BASE_URL`；空闲赛事状态回收。
- 验收 6/7：权限矩阵测试（`TestSecurityMatrix`）与审计复盘（`TestAuditReplayResetAdjustRecompute`、`docs/audit-replay.md`）。
- 安全说明见 [docs/security.md](docs/security.md)；Playwright E2E、k6 压测与演练验收归 Plan 5C/M6。
```

- [ ] **Step 3: 全量验证**

```bash
go build ./...
go vet ./...
golangci-lint run
gofmt -l internal cmd
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 -race ./...
pnpm -C web test
pnpm -C web build
pnpm -C web lint
```

Expected: 全部通过；lint 只允许既有 warning。

- [ ] **Step 4: 验收对照**

- [ ] 告警规则：`TestSharedFlagAlertNeedsThreeTeams`、`TestIPClusterAlert`、`TestEvaluateAlertsFlagsVolumeSpike`、`TestThreshold`。
- [ ] 告警可见且只读：`TestAlertsReadScopedToStaff`、`AlertsPanel` 测试。
- [ ] WS 安全：`TestConnTrackerCap`、`TestWSConnectionCap`、`TestOriginAllowed`、`TestHubDropsIdleEventState`。
- [ ] 验收 6：`TestSecurityMatrix`。
- [ ] 验收 7：`TestAuditReplayResetAdjustRecompute` + `docs/audit-replay.md`。
- [ ] 文档：`docs/security.md`、README 链接。

- [ ] **Step 5: 提交**

```bash
git add README.md docs/security.md
git commit -m "docs: document security and anti-cheat posture"
```

---

## 完成定义

- 三条反作弊规则按规格触发、去重、只告警；管理端可见且不泄漏 Flag。
- WS 每用户/token 连接上限、Origin 收紧、空闲状态回收、快照错误通用化均有测试。
- 验收 6（权限矩阵）与 7（审计复盘）有可重复测试和操作文档。
- 全量 Go/前端测试、lint、gofmt 通过；Plan 5C（Playwright/k6）与 M6 演练明确列为后续。
