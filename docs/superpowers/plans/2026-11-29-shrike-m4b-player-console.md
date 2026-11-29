# Shrike M4 选手端与实时运维台 Implementation Plan (Plan 4B)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 补齐 M4 的选手端完整 UI 与管理端实时运维台：选手可以建队/入队、看自己的靶机与 Flag、提交 Flag、看实时榜单；Staff 可以看总览、实例矩阵、重置、暂停/继续/结束、重算、加减分和公告。

**Architecture:** 复用 M4 已建的 `/api/ws` 与 `web/src/lib/realtime.ts`；新增三个只读端点（选手可见赛事、我的队伍、回合加减分列表）与一个类型化的“我的提交”响应。前端新增 `/play/*` 与 `/admin/events/$eventId/live` 两组路由，页面只做组合与调用，不引入新依赖。

**Tech Stack:** React 19、TypeScript strict、TanStack Router/Query、Tailwind CSS 4、Vitest/Testing Library；Go 1.23、chi v5、pgx v5、sqlc。

**Spec:** `docs/superpowers/specs/2026-11-28-shrike-design.md`

## Plan Series

| 计划 | 内容 |
|---|---|
| 已完成 M0–M3 | 基座、赛事配置、Docker 编排、回合/Flag/计分/提交 |
| 已完成 4A | M4 实时后端、WebSocket、公告、overview、大屏 |
| **本计划 4B** | M4 选手端完整 UI、管理端实时运维台 |
| 5 | M5–M6 反作弊、导出、备份、压测、演练验收 |

## Global Constraints

- Go 1.23+；module `github.com/decimo/shrike`；前端 React 19 + TypeScript strict + Tailwind CSS 4，不新增依赖。
- 选手端页面只允许登录用户；管理端运维台允许该赛事的 `platform_admin`/`admin`/`referee`。referee 是可操作角色：可监控、暂停/恢复、重置实例、加减分、重算；公告写与靶机拉起/对账仅 `platform_admin`/`admin`。任何写操作后端仍做角色校验。
- 选手端只能看到自己的靶机与自己的 Flag（`/api/me/gameboxes` 已按 `show_own_flag` 规则返回）；任何页面不得展示其他队伍的 Flag、`flag_hash` 或未授权的 host port。
- 选手端使用“当前可参与赛事”：`registration`/`ready`/`running`/`paused` 中最新一场；没有时页面显示空状态而不是报错。
- 管理端写操作沿用现有 API：`POST /api/admin/events/:id/gameboxes/:gameboxID/reset`、`POST /api/admin/events/:id/gameboxes/reconcile`、`POST /api/admin/events/:id/gameboxes/provision`、`POST /api/admin/events/:id/rounds/:seq/recompute`、`POST /api/admin/score-adjustments`、公告 CRUD、`POST /api/admin/events/:id/transition`。
- 所有写请求走 `api()`（自动带 CSRF）；错误展示用 `ApiError.message`，字段错误用 `error.fields`。
- 批量提交一次 1–50 条，整批消耗一个限流令牌（逐条消耗会让超过 burst 的批量永远提交不了）；响应按输入顺序返回每条结果，不回显 Flag。
- 自助重置仅在 `rules.self_reset = "cooldown"` 时开放；同一实例 60 秒冷却，只能重置自己队伍的实例。
- 实时数据统一用 `connectRealtime` + `wsURL`；选手订阅 `scoreboard,round,bulletins`，Staff 额外订阅 `gameboxes,submissions`。
- UI 文案中文；窄屏可用（选手端单列，矩阵横向滚动）。
- 一个任务一个 Conventional Commit；`go test -p 1`、`pnpm -C web test`、`pnpm -C web build`。

## Review Focus

1. **报名期可用**：赛事处于 `registration` 时，选手能创建/加入队伍；`/api/player/event` 不能因为没有 running 回合而 404。测试在 Task 1/3。
2. **Flag 保密**：选手页面与提交列表不得出现他人 Flag、`flag_hash` 或解码后的明文；自己的 Flag 只在规则允许时显示。测试在 Task 1/4。
3. **权限边界**：referee 可以暂停/恢复、重置、加减分、重算，但公告写与拉起/对账对 referee 隐藏且后端 403；非 Staff 访问 `/admin/events/:id/live` 显示无权。测试在 Task 6–9。
4. **实时与操作后的新鲜度**：重置/重算/加减分后页面立即刷新（invalidate），WS 断线重连不重复插入提交。测试在 Task 5/7/8。
5. **窄屏提交**：手机上提交 Flag 的表单与错误提示可用，不需要横向滚动。测试在 Task 4。

---

### Task 1: 选手端后端（读取、批量提交、自助重置、加减分列表）

**Files:**
- Modify: `internal/store/queries/events.sql`
- Modify: `internal/httpapi/player.go`
- Modify: `internal/httpapi/handlers.go`（`selfResetLimiter`）
- Modify: `internal/httpapi/scores.go`
- Modify: `internal/httpapi/router.go`
- Generate: `internal/store/db/*.sql.go`
- Test: `internal/httpapi/player_api_test.go`

**Interfaces:**
- Produces:
  - `GET /api/player/event` → `playerEventView`（无需登录）
  - `GET /api/player/team` → `{team: teamResponse|null}`（需登录）
  - `GET /api/me/submissions` → `{submissions: []playerSubmissionView}`（需登录）
  - `POST /api/submissions/batch` → `{results: []batchSubmissionResult}`（需登录，1–50 条）
  - `POST /api/me/gameboxes/:id/reset` → `ResetResult`（需登录，规则允许且 60s 冷却）
  - `GET /api/admin/events/:id/rounds/:seq/adjustments` → `{adjustments: []scoreAdjustmentView}`（Staff）
- Consumes: `GetTeamForUser`、`CountTeamMembers`、`ListAdjustmentsByRound`、`GetRoundBySeq`、`timePtr`、`toTeamResponse`、`requireEventRole`、`submission.Service.Submit`、`gamebox.Service.Reset`。

- [ ] **Step 1: 写失败测试**

`internal/httpapi/player_api_test.go`：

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
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

type playerAPIEnv struct {
	pool    *pgxpool.Pool
	h       http.Handler
	eventID int64
	token   string
	csrf    string
	userID  int64
	teamID  int64
}

func newPlayerAPIEnv(t *testing.T, status string) playerAPIEnv {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{
		Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status,registration_mode,round_duration_seconds)
		 VALUES ('play','screen-play',$1,'open_approval',300) RETURNING id`, status).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	token, csrf, userID := newTestUserSession(t, pool, q, "player", "user")
	return playerAPIEnv{pool: pool, h: h, eventID: eventID, token: token, csrf: csrf, userID: userID}
}

func (e playerAPIEnv) get(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: e.token})
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func TestPlayerEventVisibleDuringRegistration(t *testing.T) {
	env := newPlayerAPIEnv(t, "registration")
	rec := env.get(t, "/api/player/event")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var body playerEventView
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.ID != env.eventID || body.Status != "registration" || body.RegistrationMode != "open_approval" {
		t.Fatalf("event = %+v", body)
	}
	if body.RoundDurationSeconds != 300 {
		t.Fatalf("round duration = %d", body.RoundDurationSeconds)
	}
}

func TestPlayerTeamCreateAndRead(t *testing.T) {
	env := newPlayerAPIEnv(t, "registration")
	rec := env.get(t, "/api/player/team")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var empty struct {
		Team *teamResponse `json:"team"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &empty); err != nil || empty.Team != nil {
		t.Fatalf("empty team = %+v err = %v", empty, err)
	}

	created := postJSONCSRF(t, env.h, "/api/teams", env.token, env.csrf,
		map[string]any{"event_id": env.eventID, "name": "Blue", "affiliation": "ACME"})
	if created.Code != http.StatusCreated {
		t.Fatalf("create team = %d: %s", created.Code, created.Body.String())
	}
	rec = env.get(t, "/api/player/team")
	var body struct {
		Team *teamResponse `json:"team"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Team == nil || body.Team.Name != "Blue" || body.Team.Status != "pending" || body.Team.MemberCount != 1 {
		t.Fatalf("team = %+v", body.Team)
	}
}

func TestPlayerSubmissionsAreTyped(t *testing.T) {
	env := newPlayerAPIEnv(t, "running")
	ctx := context.Background()
	var teamID, targetID, roundID, gameboxID int64
	if err := env.pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','inv-blue','approved') RETURNING id`,
		env.eventID).Scan(&teamID); err != nil {
		t.Fatalf("team: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO team_members (team_id,user_id,event_id,role) VALUES ($1,$2,$3,'captain')`,
		teamID, env.userID, env.eventID); err != nil {
		t.Fatalf("member: %v", err)
	}
	if err := env.pool.QueryRow(ctx,
		`INSERT INTO targets (event_id,name,image,internal_port) VALUES ($1,'shop','img',80) RETURNING id`,
		env.eventID).Scan(&targetID); err != nil {
		t.Fatalf("target: %v", err)
	}
	if err := env.pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at)
		 VALUES ($1,1,'running',now(),now()+interval '5 minutes') RETURNING id`,
		env.eventID).Scan(&roundID); err != nil {
		t.Fatalf("round: %v", err)
	}
	if err := env.pool.QueryRow(ctx,
		`INSERT INTO gameboxes (event_id,team_id,target_id,status) VALUES ($1,$2,$3,'running') RETURNING id`,
		env.eventID, teamID, targetID).Scan(&gameboxID); err != nil {
		t.Fatalf("gamebox: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO flag_submissions (event_id,round_id,submitter_team_id,victim_gamebox_id,flag_hash,is_valid,points)
		 VALUES ($1,$2,$3,$4,'\x0102'::bytea,true,50)`,
		env.eventID, roundID, teamID, gameboxID); err != nil {
		t.Fatalf("submission: %v", err)
	}

	rec := env.get(t, "/api/me/submissions")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Submissions []playerSubmissionView `json:"submissions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Submissions) != 1 {
		t.Fatalf("submissions = %+v", body.Submissions)
	}
	got := body.Submissions[0]
	if got.RoundSeq != 1 || got.TargetName != "shop" || got.Points != 50 || got.VictimTeamName != "Blue" {
		t.Fatalf("submission = %+v", got)
	}
	if containsFold(rec.Body.String(), "flag_hash") {
		t.Fatalf("submissions leaked flag_hash: %s", rec.Body.String())
	}
}

func TestRoundAdjustmentsReadOnlyForReferee(t *testing.T) {
	env := newPlayerAPIEnv(t, "running")
	ctx := context.Background()
	var roundID, teamID int64
	if err := env.pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at)
		 VALUES ($1,1,'running',now(),now()+interval '5 minutes') RETURNING id`, env.eventID).Scan(&roundID); err != nil {
		t.Fatalf("round: %v", err)
	}
	if err := env.pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','inv-blue','approved') RETURNING id`,
		env.eventID).Scan(&teamID); err != nil {
		t.Fatalf("team: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO score_adjustments (event_id,team_id,round_id,points,reason) VALUES ($1,$2,$3,15,'补偿')`,
		env.eventID, teamID, roundID); err != nil {
		t.Fatalf("adjustment: %v", err)
	}

	path := "/api/admin/events/" + strconv.FormatInt(env.eventID, 10) + "/rounds/1/adjustments"
	rec := env.get(t, path)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("player adjustment read = %d, want 403", rec.Code)
	}

	refToken, _, refID := newTestUserSession(t, env.pool, db.New(env.pool), "ref", "user")
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO event_staff (event_id,user_id,role) VALUES ($1,$2,'referee')`, env.eventID, refID); err != nil {
		t.Fatalf("staff: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: refToken})
	rec = httptest.NewRecorder()
	env.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("referee adjustment read = %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Adjustments []scoreAdjustmentView `json:"adjustments"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Adjustments) != 1 || body.Adjustments[0].Points != 15 {
		t.Fatalf("adjustments = %+v", body.Adjustments)
	}
}
```

（`containsFold` 是本测试文件内的 3 行 helper，用 `strings.Contains(strings.ToLower(...), ...)`。`strconv`、`httptest`、`strings` 记得加入 imports。）

批量提交与自助重置复用 `player_test.go` 的 `newPlayerEnv(t)`（已有 blue/red 两队、两个有效 Flag、Fake 运行时）：

```go
func TestPlayerBatchSubmit(t *testing.T) {
	env := newPlayerEnv(t)
	rec := postJSONCSRF(t, env.h, "/api/submissions/batch", env.redTok, env.redCSRF,
		map[string]any{"flags": []string{env.blueFlag, "nope"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("batch status = %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Results []batchSubmissionResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Results) != 2 {
		t.Fatalf("results = %+v", body.Results)
	}
	if !body.Results[0].Accepted || body.Results[0].Points != 50 {
		t.Fatalf("first result = %+v", body.Results[0])
	}
	if body.Results[1].Accepted || body.Results[1].Code != "invalid_format" {
		t.Fatalf("second result = %+v", body.Results[1])
	}
	if containsFold(rec.Body.String(), "flag{") {
		t.Fatalf("batch response echoed a flag: %s", rec.Body.String())
	}
}

func TestPlayerSelfResetRespectsRuleAndCooldown(t *testing.T) {
	env := newPlayerEnv(t)
	ctx := context.Background()
	var gameboxID int64
	if err := env.pool.QueryRow(ctx,
		`SELECT g.id FROM gameboxes g JOIN teams t ON t.id=g.team_id WHERE t.name='Red'`).Scan(&gameboxID); err != nil {
		t.Fatalf("red gamebox: %v", err)
	}
	path := "/api/me/gameboxes/" + strconv.FormatInt(gameboxID, 10) + "/reset"

	rec := postJSONCSRF(t, env.h, path, env.redTok, env.redCSRF, nil)
	if rec.Code != http.StatusForbidden || !containsFold(rec.Body.String(), "self_reset_disabled") {
		t.Fatalf("self reset off = %d: %s", rec.Code, rec.Body.String())
	}

	if _, err := env.pool.Exec(ctx, `UPDATE events SET rules='{"self_reset":"cooldown"}'::jsonb WHERE id=$1`, env.eventID); err != nil {
		t.Fatalf("enable self reset: %v", err)
	}
	rec = postJSONCSRF(t, env.h, path, env.redTok, env.redCSRF, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("self reset = %d: %s", rec.Code, rec.Body.String())
	}
	rec = postJSONCSRF(t, env.h, path, env.redTok, env.redCSRF, nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("self reset cooldown = %d, want 429", rec.Code)
	}

	// 不能重置别队的实例。
	rec = postJSONCSRF(t, env.h, path, env.blueTok, env.blueCSRF, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-team reset = %d, want 404", rec.Code)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run 'TestPlayerEvent|TestPlayerTeam|TestPlayerSubmissions|TestRoundAdjustments|TestPlayerBatch|TestPlayerSelfReset' -v
```

Expected: FAIL（`undefined: playerEventView`、路由 404、`undefined: batchSubmissionResult`）。

- [ ] **Step 3: 加查询**

`internal/store/queries/events.sql` 追加：

```sql
-- name: GetPlayerEvent :one
SELECT * FROM events
WHERE status IN ('registration','ready','running','paused')
ORDER BY created_at DESC
LIMIT 1;
```

Run:

```bash
make generate
```

- [ ] **Step 4: 实现选手端点**

`internal/httpapi/player.go` 追加：

```go
type playerEventView struct {
	ID                   int64           `json:"id"`
	Name                 string          `json:"name"`
	Description          string          `json:"description"`
	Status               string          `json:"status"`
	RegistrationMode     string          `json:"registration_mode"`
	StartAt              *time.Time      `json:"start_at"`
	EndAt                *time.Time      `json:"end_at"`
	RoundDurationSeconds int32           `json:"round_duration_seconds"`
	Rules                json.RawMessage `json:"rules"`
	FlagFormat           string          `json:"flag_format"`
}

func (h *Handlers) playerEvent(w http.ResponseWriter, r *http.Request) {
	ev, err := h.q.GetPlayerEvent(r.Context())
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "no_event", "当前没有可参与的赛事")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, playerEventView{
		ID: ev.ID, Name: ev.Name, Description: ev.Description, Status: ev.Status,
		RegistrationMode: ev.RegistrationMode,
		StartAt: timePtr(ev.StartAt), EndAt: timePtr(ev.EndAt),
		RoundDurationSeconds: ev.RoundDurationSeconds,
		Rules: json.RawMessage(ev.Rules), FlagFormat: ev.FlagFormat,
	})
}

func (h *Handlers) myTeam(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	ev, err := h.q.GetPlayerEvent(r.Context())
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSON(w, http.StatusOK, map[string]any{"team": nil})
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	tm, err := h.q.GetTeamForUser(r.Context(), db.GetTeamForUserParams{EventID: ev.ID, UserID: su.UserID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSON(w, http.StatusOK, map[string]any{"team": nil})
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	count, err := h.q.CountTeamMembers(r.Context(), tm.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"team": toTeamResponse(tm, count)})
}
```

`mySubmissions` 改为显式视图（替换原来的 `db.ListSubmissionsForTeamRow` 直出）：

```go
type playerSubmissionView struct {
	ID             int64     `json:"id"`
	RoundSeq       int32     `json:"round_seq"`
	TargetName     string    `json:"target_name"`
	VictimTeamName string    `json:"victim_team_name"`
	IsValid        bool      `json:"is_valid"`
	Reason         string    `json:"reason"`
	Points         int32     `json:"points"`
	CreatedAt      time.Time `json:"created_at"`
}
```

在 `mySubmissions` 的查询成功后：

```go
	out := make([]playerSubmissionView, 0, len(rows))
	for _, row := range rows {
		out = append(out, playerSubmissionView{
			ID: row.ID, RoundSeq: row.RoundSeq, TargetName: row.TargetName,
			VictimTeamName: row.VictimTeamName, IsValid: row.IsValid,
			Reason: row.Reason, Points: row.Points, CreatedAt: row.CreatedAt.Time,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"submissions": out})
```

- [ ] **Step 5: 实现回合加减分读取**

`internal/httpapi/scores.go` 追加：

```go
func (h *Handlers) roundAdjustments(w http.ResponseWriter, r *http.Request) {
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
	roundRow, err := h.q.GetRoundBySeq(r.Context(), db.GetRoundBySeqParams{EventID: id, Seq: int32(seq)})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "round_not_found", "回合不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	rows, err := h.q.ListAdjustmentsByRound(r.Context(), roundRow.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]scoreAdjustmentView, 0, len(rows))
	for _, row := range rows {
		view := scoreAdjustmentView{
			ID: row.ID, EventID: row.EventID, TeamID: row.TeamID, RoundID: row.RoundID,
			Points: row.Points, Reason: row.Reason, CreatedAt: row.CreatedAt.Time,
		}
		if row.CreatedBy.Valid {
			view.CreatedBy = &row.CreatedBy.Int64
		}
		out = append(out, view)
	}
	writeJSON(w, http.StatusOK, map[string]any{"adjustments": out})
}
```

- [ ] **Step 6: 批量提交与自助重置**

`internal/httpapi/player.go` 追加：

```go
type batchSubmissionResult struct {
	Accepted bool   `json:"accepted"`
	Points   int    `json:"points"`
	RoundSeq int32  `json:"round_seq"`
	Code     string `json:"code,omitempty"`
	Message  string `json:"message,omitempty"`
}

// submitFlags accepts 1-50 flags per request. One rate-limit token covers the
// whole batch: per-flag tokens would make any batch larger than the burst
// impossible to submit.
func (h *Handlers) submitFlags(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	var req struct {
		Flags []string `json:"flags"`
	}
	if !decodeStrictJSON(w, r, &req) {
		return
	}
	if len(req.Flags) == 0 || len(req.Flags) > 50 {
		writeError(w, http.StatusBadRequest, "bad_flags", "一次需要提交 1–50 个 Flag")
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
	if !h.submitLimiter.Allow(submitLimiterKey+strconv.FormatInt(team.ID, 10), rate.Every(6*time.Second), submitPerTeamBurst) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "提交过于频繁")
		return
	}
	if h.submissions == nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}

	results := make([]batchSubmissionResult, 0, len(req.Flags))
	acceptedIDs := make([]int64, 0, len(req.Flags))
	for _, raw := range req.Flags {
		res, err := h.submissions.Submit(r.Context(), ev, team.ID, raw)
		item := batchSubmissionResult{}
		switch {
		case errors.Is(err, submission.ErrInvalidFormat):
			item.Code, item.Message = "invalid_format", "Flag 格式不正确"
		case errors.Is(err, submission.ErrNotFound):
			item.Code, item.Message = "not_found", "Flag 不存在"
		case errors.Is(err, submission.ErrSelf):
			item.Code, item.Message = "self", "不能提交本队 Flag"
		case errors.Is(err, submission.ErrDuplicate):
			item.Code, item.Message = "duplicate", "本回合已提交过该 Flag"
		case errors.Is(err, submission.ErrClosed):
			item.Code, item.Message = "closed", "当前不在提交窗口"
		case err != nil:
			item.Code, item.Message = "internal", "服务器错误"
		default:
			item.Accepted, item.Points, item.RoundSeq = true, res.Points, res.RoundSeq
			acceptedIDs = append(acceptedIDs, res.SubmissionID)
		}
		results = append(results, item)
	}
	for _, id := range acceptedIDs {
		h.publishSubmission(r.Context(), ev.ID, id)
	}
	if len(acceptedIDs) > 0 {
		h.publishLiveScoreboard(r.Context(), ev.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (h *Handlers) selfResetGamebox(w http.ResponseWriter, r *http.Request) {
	gameboxID, ok := gameboxIDParam(w, r)
	if !ok {
		return
	}
	su, _ := sessionFrom(r.Context())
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
	gb, err := h.q.GetGamebox(r.Context(), gameboxID)
	if err != nil || gb.TeamID != team.ID {
		// 不区分“不存在”和“不是你的”，避免探测别队实例。
		writeError(w, http.StatusNotFound, "gamebox_not_found", "实例不存在")
		return
	}
	rules, err := event.ParseRules(ev.Rules)
	if err != nil {
		rules = event.DefaultRules()
	}
	if rules.SelfReset != "cooldown" {
		writeError(w, http.StatusForbidden, "self_reset_disabled", "本赛事未开启自助重置")
		return
	}
	if !h.selfResetLimiter.Allow("self-reset:"+strconv.FormatInt(gameboxID, 10), rate.Every(60*time.Second), 1) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "重置过于频繁，请稍后再试")
		return
	}
	if h.gameboxes == nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	result, err := h.gameboxes.Reset(r.Context(), gameboxID)
	switch {
	case errors.Is(err, gamebox.ErrBusy):
		writeError(w, http.StatusConflict, "gamebox_busy", "实例正在创建或重置，请稍后再试")
	case errors.Is(err, gamebox.ErrEventState):
		writeError(w, http.StatusConflict, "event_not_resettable", "当前赛事状态不能重置实例")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
	default:
		writeJSON(w, http.StatusOK, result)
	}
}
```

`handlers.go`：`Handlers` 增加 `selfResetLimiter *keyedLimiter`，`newHandlers` 增加 `selfResetLimiter: newKeyedLimiter()`。

- [ ] **Step 7: 路由**

`router.go` `/api` 组内、`/admin` 外：

```go
		r.Get("/player/event", h.playerEvent)
		r.Get("/player/team", h.requireSession(h.myTeam))
		r.Post("/submissions/batch", h.requireSession(h.submitFlags))
		r.Post("/me/gameboxes/{id}/reset", h.requireSession(h.selfResetGamebox))
```

`r.Get("/me/submissions", ...)` 已存在，无需改。`/admin` 组内：

```go
			r.Get("/events/{id}/rounds/{seq}/adjustments", h.requireSession(h.roundAdjustments))
```

- [ ] **Step 8: 运行测试**

```bash
make generate
go build ./...
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run 'TestPlayer|TestRoundAdjustments' -v
```

Expected: PASS（含既有 `TestPlayer*` 测试）。

- [ ] **Step 9: 提交**

```bash
git add internal/store internal/httpapi
git commit -m "feat: add player APIs for reads, batch submit and self reset"
```

---

### Task 2: 选手端 API 客户端与页面外壳

**Files:**
- Modify: `web/src/lib/types.ts`
- Create: `web/src/lib/player.ts`
- Test: `web/src/lib/player.test.ts`
- Create: `web/src/pages/play/PageShell.tsx`
- Create: `web/src/pages/play/useRequireLogin.ts`

**Interfaces:**
- Produces:
  - `playerApi.event/team/createTeam/joinTeam/gameboxes/submit/submitBatch/selfReset/submissions/members/rename/removeMember/bulletins`
  - 类型 `PlayerEvent`、`MyGamebox`、`MySubmission`、`SubmitResult`、`BatchSubmissionResult`、`ResetResult`
  - `useRequireLogin()`、`PlayPageShell`

- [ ] **Step 1: 写失败测试**

`web/src/lib/player.test.ts`：

```ts
import { afterEach, describe, expect, it, vi } from 'vitest'
import { playerApi } from './player'

function jsonResponse(body: unknown) {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { 'Content-Type': 'application/json' },
  })
}

describe('playerApi', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('reads the player event', async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse({ id: 7, status: 'registration' }))
    vi.stubGlobal('fetch', fetchMock)
    await playerApi.event()
    expect(fetchMock.mock.calls[0][0]).toBe('/api/player/event')
  })

  it('posts a flag submission', async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse({ accepted: true, points: 50, round_seq: 3 }))
    vi.stubGlobal('fetch', fetchMock)
    await playerApi.submit('flag{abc}')
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe('/api/submissions')
    expect(init.method).toBe('POST')
    expect(init.body).toBe(JSON.stringify({ flag: 'flag{abc}' }))
  })

  it('posts a batch of flags', async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse({ results: [] }))
    vi.stubGlobal('fetch', fetchMock)
    await playerApi.submitBatch(['flag{a}', 'flag{b}'])
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe('/api/submissions/batch')
    expect(init.body).toBe(JSON.stringify({ flags: ['flag{a}', 'flag{b}'] }))
  })
})
```

- [ ] **Step 2: 运行测试确认失败**

```bash
pnpm -C web test -- player
```

Expected: FAIL（模块不存在）。

- [ ] **Step 3: 类型与客户端**

`web/src/lib/types.ts` 追加：

```ts
export type PlayerEvent = {
  id: number
  name: string
  description: string
  status: EventStatus
  registration_mode: 'closed' | 'invite' | 'open_approval'
  start_at: string | null
  end_at: string | null
  round_duration_seconds: number
  rules: EventRules
  flag_format: string
}

export type MyGamebox = {
  id: number
  target_name: string
  host_port?: number
  status: string
  flag?: string
}

export type MySubmission = {
  id: number
  round_seq: number
  target_name: string
  victim_team_name: string
  is_valid: boolean
  reason: string
  points: number
  created_at: string
}

export type SubmitResult = { accepted: boolean; points: number; round_seq: number }

export type BatchSubmissionResult = {
  accepted: boolean
  points: number
  round_seq: number
  code?: string
  message?: string
}

export type ResetResult = { gamebox_id: number; host_port: number; port_changed: boolean }
```

`web/src/lib/player.ts`：

```ts
import { api } from './api'
import type {
  BatchSubmissionResult, BulletinRow, MyGamebox, MySubmission, PlayerEvent,
  ResetResult, SubmitResult, Team, TeamMember,
} from './types'

export const playerApi = {
  event: () => api<PlayerEvent>('/player/event'),
  team: () => api<{ team: Team | null }>('/player/team'),
  createTeam: (eventId: number, name: string, affiliation: string) =>
    api<Team>('/teams', {
      method: 'POST',
      body: JSON.stringify({ event_id: eventId, name, affiliation }),
    }),
  joinTeam: (inviteCode: string) =>
    api<Team>('/teams/join', {
      method: 'POST',
      body: JSON.stringify({ invite_code: inviteCode }),
    }),
  gameboxes: () => api<{ gameboxes: MyGamebox[] }>('/me/gameboxes'),
  submit: (flag: string) =>
    api<SubmitResult>('/submissions', { method: 'POST', body: JSON.stringify({ flag }) }),
  submitBatch: (flags: string[]) =>
    api<{ results: BatchSubmissionResult[] }>('/submissions/batch', {
      method: 'POST',
      body: JSON.stringify({ flags }),
    }),
  selfReset: (gameboxId: number) =>
    api<ResetResult>(`/me/gameboxes/${gameboxId}/reset`, { method: 'POST' }),
  bulletins: (eventId: number) =>
    api<{ bulletins: BulletinRow[] }>(`/events/${eventId}/bulletins`),
  submissions: () => api<{ submissions: MySubmission[] }>('/me/submissions'),
  members: (teamId: number) => api<{ members: TeamMember[] }>(`/teams/${teamId}/members`),
  rename: (teamId: number, name: string, affiliation: string) =>
    api<Team>(`/teams/${teamId}`, {
      method: 'PATCH',
      body: JSON.stringify({ name, affiliation }),
    }),
  removeMember: (teamId: number, userId: number) =>
    api<void>(`/teams/${teamId}/members/${userId}`, { method: 'DELETE' }),
}
```

- [ ] **Step 4: 登录守卫与页面外壳**

`web/src/pages/play/useRequireLogin.ts`：

```ts
import { useNavigate } from '@tanstack/react-router'
import { useEffect } from 'react'
import { useMe } from '@/lib/auth'

export function useRequireLogin() {
  const me = useMe()
  const navigate = useNavigate()
  useEffect(() => {
    if (me.isSuccess && !me.data) {
      void navigate({ to: '/login' })
    }
  }, [me.isSuccess, me.data, navigate])
  return me
}
```

`web/src/pages/play/PageShell.tsx`：

```tsx
import type { ReactNode } from 'react'

export function PlayPageShell({
  title,
  subtitle,
  actions,
  children,
}: {
  title: string
  subtitle?: string
  actions?: ReactNode
  children: ReactNode
}) {
  return (
    <section className="mx-auto w-full max-w-3xl space-y-5">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold">{title}</h1>
          {subtitle ? <p className="mt-1 text-sm text-slate-400">{subtitle}</p> : null}
        </div>
        {actions}
      </header>
      {children}
    </section>
  )
}
```

- [ ] **Step 5: 运行测试与构建**

```bash
pnpm -C web test -- player
pnpm -C web build
```

Expected: PASS、构建通过。

- [ ] **Step 6: 提交**

```bash
git add web/src
git commit -m "feat: add player client and routes"
```

---

### Task 3: 选手队伍页

**Files:**
- Create: `web/src/pages/play/PlayTeamPage.tsx`
- Test: `web/src/pages/play/PlayTeamPage.test.tsx`

**Interfaces:**
- Consumes: `playerApi.event/team/createTeam/joinTeam/members/rename/removeMember`、`useRequireLogin`、`PlayPageShell`、`useMe`。
- Produces: `/play/team` 页面。

- [ ] **Step 1: 写失败测试**

`web/src/pages/play/PlayTeamPage.test.tsx`：

```tsx
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { playerApi } from '@/lib/player'
import { PlayTeamPage } from './PlayTeamPage'

vi.mock('@/lib/auth', () => ({
  useMe: () => ({
    isSuccess: true,
    data: { user: { id: 1, username: 'player', role: 'user' }, csrf_token: '' },
  }),
}))

vi.mock('@/lib/player', () => ({
  playerApi: {
    event: vi.fn(),
    team: vi.fn(),
    createTeam: vi.fn(),
    joinTeam: vi.fn(),
    members: vi.fn(),
    rename: vi.fn(),
    removeMember: vi.fn(),
  },
}))

const event = {
  id: 7, name: 'Demo', description: '', status: 'registration',
  registration_mode: 'open_approval', start_at: null, end_at: null,
  round_duration_seconds: 300, rules: {}, flag_format: 'flag',
}

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <PlayTeamPage />
    </QueryClientProvider>,
  )
}

describe('PlayTeamPage', () => {
  beforeEach(() => {
    vi.mocked(playerApi.event).mockResolvedValue(event as never)
    vi.mocked(playerApi.team).mockResolvedValue({ team: null })
    vi.mocked(playerApi.members).mockResolvedValue({ members: [] })
  })

  it('creates a team during registration', async () => {
    vi.mocked(playerApi.createTeam).mockResolvedValue({ id: 1, name: 'Blue' } as never)
    renderPage()
    expect(await screen.findByText('创建队伍')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('队名'), { target: { value: 'Blue' } })
    fireEvent.change(screen.getByLabelText('单位/学校'), { target: { value: 'ACME' } })
    fireEvent.click(screen.getByRole('button', { name: '创建队伍' }))
    await waitFor(() =>
      expect(playerApi.createTeam).toHaveBeenCalledWith(7, 'Blue', 'ACME'),
    )
  })

  it('joins a team with an invite code', async () => {
    vi.mocked(playerApi.joinTeam).mockResolvedValue({ id: 2, name: 'Red' } as never)
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: '加入队伍' }))
    fireEvent.change(screen.getByLabelText('邀请码'), { target: { value: 'inv-123' } })
    fireEvent.click(screen.getByRole('button', { name: '确认加入' }))
    await waitFor(() => expect(playerApi.joinTeam).toHaveBeenCalledWith('inv-123'))
  })

  it('shows members and lets the captain remove one', async () => {
    vi.mocked(playerApi.team).mockResolvedValue({
      team: { id: 1, name: 'Blue', status: 'approved', invite_code: 'inv-blue', member_count: 2 },
    } as never)
    vi.mocked(playerApi.members).mockResolvedValue({
      members: [
        { user_id: 1, username: 'player', role: 'captain' },
        { user_id: 2, username: 'mate', role: 'member' },
      ],
    })
    vi.mocked(playerApi.removeMember).mockResolvedValue(undefined)
    renderPage()
    expect(await screen.findByText('mate')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '移除 mate' }))
    await waitFor(() => expect(playerApi.removeMember).toHaveBeenCalledWith(1, 2))
  })
})
```

- [ ] **Step 2: 运行测试确认失败**

```bash
pnpm -C web test -- PlayTeamPage
```

Expected: FAIL（组件不存在）。

- [ ] **Step 3: 实现页面**

`web/src/pages/play/PlayTeamPage.tsx`：

```tsx
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { ApiError } from '@/lib/api'
import { useMe } from '@/lib/auth'
import { playerApi } from '@/lib/player'
import { PlayPageShell } from './PageShell'
import { useRequireLogin } from './useRequireLogin'

const statusLabel: Record<string, string> = {
  pending: '待审核',
  approved: '已通过',
  rejected: '已拒绝',
}

function errorText(error: unknown): string {
  if (error instanceof ApiError) return error.message
  return '操作失败，请稍后重试。'
}

export function PlayTeamPage() {
  const me = useRequireLogin()
  const queryClient = useQueryClient()
  const [mode, setMode] = useState<'create' | 'join'>('create')
  const [name, setName] = useState('')
  const [affiliation, setAffiliation] = useState('')
  const [inviteCode, setInviteCode] = useState('')

  const eventQuery = useQuery({ queryKey: ['player-event'], queryFn: playerApi.event, retry: false })
  const teamQuery = useQuery({ queryKey: ['player-team'], queryFn: playerApi.team, retry: false })
  const team = teamQuery.data?.team ?? null
  const membersQuery = useQuery({
    queryKey: ['player-team-members', team?.id],
    queryFn: () => playerApi.members(team!.id),
    enabled: team !== null,
  })

  const refresh = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ['player-team'] }),
      queryClient.invalidateQueries({ queryKey: ['player-team-members'] }),
    ])
  }

  const createTeam = useMutation({
    mutationFn: () => playerApi.createTeam(eventQuery.data!.id, name.trim(), affiliation.trim()),
    onSuccess: refresh,
  })
  const joinTeam = useMutation({
    mutationFn: () => playerApi.joinTeam(inviteCode.trim()),
    onSuccess: refresh,
  })
  const renameTeam = useMutation({
    mutationFn: () => playerApi.rename(team!.id, name.trim(), affiliation.trim()),
    onSuccess: refresh,
  })
  const removeMember = useMutation({
    mutationFn: (userId: number) => playerApi.removeMember(team!.id, userId),
    onSuccess: refresh,
  })

  if (me.isLoading || eventQuery.isLoading || teamQuery.isLoading) {
    return <PlayPageShell title="我的队伍"><p className="text-slate-400">加载中…</p></PlayPageShell>
  }
  if (!eventQuery.data) {
    return <PlayPageShell title="我的队伍"><p className="text-slate-400">当前没有可参与的赛事。</p></PlayPageShell>
  }

  const event = eventQuery.data
  const registrationOpen = event.status === 'registration'
  const myMember = membersQuery.data?.members.find((m) => m.user_id === me.data?.user.id)
  const isCaptain = myMember?.role === 'captain'

  if (!team) {
    const mutation = mode === 'create' ? createTeam : joinTeam
    return (
      <PlayPageShell title="我的队伍" subtitle={`${event.name} · 报名阶段`}>
        <div className="flex gap-2">
          <Button variant={mode === 'create' ? 'default' : 'outline'} onClick={() => setMode('create')}>
            创建队伍
          </Button>
          <Button variant={mode === 'join' ? 'default' : 'outline'} onClick={() => setMode('join')}>
            加入队伍
          </Button>
        </div>
        {!registrationOpen ? (
          <p className="text-sm text-amber-300">赛事已进入 {event.status}，当前不能创建或加入队伍。</p>
        ) : null}
        <Card>
          <CardContent className="space-y-3 pt-6">
            {mode === 'create' ? (
              <>
                <div className="space-y-1">
                  <Label htmlFor="team-name">队名</Label>
                  <Input id="team-name" value={name} onChange={(e) => setName(e.target.value)} />
                </div>
                <div className="space-y-1">
                  <Label htmlFor="team-affiliation">单位/学校</Label>
                  <Input id="team-affiliation" value={affiliation} onChange={(e) => setAffiliation(e.target.value)} />
                </div>
                <Button
                  disabled={!registrationOpen || !name.trim() || mutation.isPending}
                  onClick={() => mutation.mutate()}
                >
                  创建队伍
                </Button>
              </>
            ) : (
              <>
                <div className="space-y-1">
                  <Label htmlFor="invite-code">邀请码</Label>
                  <Input id="invite-code" value={inviteCode} onChange={(e) => setInviteCode(e.target.value)} />
                </div>
                <Button
                  disabled={!registrationOpen || !inviteCode.trim() || mutation.isPending}
                  onClick={() => mutation.mutate()}
                >
                  确认加入
                </Button>
              </>
            )}
            {mutation.error ? <p className="text-sm text-red-400">{errorText(mutation.error)}</p> : null}
          </CardContent>
        </Card>
      </PlayPageShell>
    )
  }

  return (
    <PlayPageShell
      title={team.name}
      subtitle={team.affiliation || '未填写单位'}
      actions={<Badge variant={team.status === 'approved' ? 'success' : 'warning'}>{statusLabel[team.status] ?? team.status}</Badge>}
    >
      <Card>
        <CardHeader><CardTitle>邀请码</CardTitle></CardHeader>
        <CardContent className="flex items-center gap-3">
          <code className="rounded bg-white/10 px-3 py-1 text-sm">{team.invite_code}</code>
          <Button
            variant="outline"
            size="sm"
            onClick={() => void navigator.clipboard?.writeText(team.invite_code)}
          >
            复制
          </Button>
        </CardContent>
      </Card>

      <Card>
        <CardHeader><CardTitle>成员</CardTitle></CardHeader>
        <CardContent className="space-y-2">
          {(membersQuery.data?.members ?? []).map((member) => (
            <div key={member.user_id} className="flex items-center justify-between gap-3">
              <span className="text-sm">
                {member.username}
                {member.user_id === me.data?.user.id ? '（我）' : ''}
                <span className="ml-2 text-xs text-slate-500">{member.role === 'captain' ? '队长' : '队员'}</span>
              </span>
              {isCaptain && registrationOpen && member.user_id !== me.data?.user.id ? (
                <Button
                  variant="ghost"
                  size="sm"
                  aria-label={`移除 ${member.username}`}
                  onClick={() => removeMember.mutate(member.user_id)}
                >
                  移除
                </Button>
              ) : null}
            </div>
          ))}
          {removeMember.error ? <p className="text-sm text-red-400">{errorText(removeMember.error)}</p> : null}
        </CardContent>
      </Card>

      {isCaptain && registrationOpen ? (
        <Card>
          <CardHeader><CardTitle>修改资料</CardTitle></CardHeader>
          <CardContent className="space-y-3">
            <div className="space-y-1">
              <Label htmlFor="rename-team">队名</Label>
              <Input id="rename-team" value={name || team.name} onChange={(e) => setName(e.target.value)} />
            </div>
            <div className="space-y-1">
              <Label htmlFor="rename-affiliation">单位/学校</Label>
              <Input
                id="rename-affiliation"
                value={affiliation || team.affiliation}
                onChange={(e) => setAffiliation(e.target.value)}
              />
            </div>
            <Button
              disabled={renameTeam.isPending}
              onClick={() => renameTeam.mutate()}
            >
              保存
            </Button>
            {renameTeam.error ? <p className="text-sm text-red-400">{errorText(renameTeam.error)}</p> : null}
          </CardContent>
        </Card>
      ) : null}
    </PlayPageShell>
  )
}
```

（`Badge`/`Button` 的 `variant`、`size` 使用 `web/src/components/ui` 的现有导出：`default/outline/ghost/destructive` 与 `sm/default`。）

- [ ] **Step 4: 运行测试**

```bash
pnpm -C web test -- PlayTeamPage
```

Expected: PASS。

- [ ] **Step 5: 注册路由**

`web/src/router.tsx`：

```tsx
import { PlayTeamPage } from './pages/play/PlayTeamPage'

const playTeamRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/play/team',
  component: PlayTeamPage,
})
```

加入 `routeTree.addChildren([...])`。

- [ ] **Step 6: 提交**

```bash
git add web/src/pages/play web/src/router.tsx
git commit -m "feat: add player team page"
```

---

### Task 4: 选手主页（靶机、提交、最近提交）

**Files:**
- Create: `web/src/pages/play/PlayPage.tsx`
- Test: `web/src/pages/play/PlayPage.test.tsx`

**Interfaces:**
- Consumes: `playerApi.event/team/gameboxes/submit/submissions`、`useRequireLogin`、`PlayPageShell`、`ApiError`。
- Produces: `/play` 页面。

- [ ] **Step 1: 写失败测试**

`web/src/pages/play/PlayPage.test.tsx`：

```tsx
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@/lib/api'
import { playerApi } from '@/lib/player'
import { PlayPage } from './PlayPage'

vi.mock('@/lib/auth', () => ({
  useMe: () => ({
    isSuccess: true,
    data: { user: { id: 1, username: 'player', role: 'user' }, csrf_token: '' },
  }),
}))
vi.mock('@/lib/player', () => ({
  playerApi: {
    event: vi.fn(), team: vi.fn(), gameboxes: vi.fn(),
    submit: vi.fn(), submitBatch: vi.fn(), selfReset: vi.fn(),
    submissions: vi.fn(), bulletins: vi.fn(),
  },
}))

const event = {
  id: 7, name: 'Demo', description: '', status: 'running',
  registration_mode: 'open_approval', start_at: null, end_at: null,
  round_duration_seconds: 300, rules: { show_own_flag: true }, flag_format: 'flag',
}

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <PlayPage />
    </QueryClientProvider>,
  )
}

describe('PlayPage', () => {
  beforeEach(() => {
    vi.mocked(playerApi.event).mockResolvedValue(event as never)
    vi.mocked(playerApi.team).mockResolvedValue({
      team: { id: 1, name: 'Blue', status: 'approved', invite_code: 'inv', member_count: 1 },
    } as never)
    vi.mocked(playerApi.gameboxes).mockResolvedValue({
      gameboxes: [
        { id: 9, target_name: 'shop', host_port: 31001, status: 'running', flag: 'flag{own}' },
      ],
    })
    vi.mocked(playerApi.submissions).mockResolvedValue({ submissions: [] })
    vi.mocked(playerApi.bulletins).mockResolvedValue({ bulletins: [] })
  })

  it('shows own gamebox, flag and submits a captured flag', async () => {
    vi.mocked(playerApi.submit).mockResolvedValue({ accepted: true, points: 50, round_seq: 1 })
    renderPage()
    expect(await screen.findByText('shop')).toBeInTheDocument()
    expect(screen.getByText('flag{own}')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('提交 Flag'), { target: { value: 'flag{captured}' } })
    fireEvent.click(screen.getByRole('button', { name: '提交' }))
    await waitFor(() => expect(playerApi.submit).toHaveBeenCalledWith('flag{captured}'))
    expect(await screen.findByText(/得分 \+50/)).toBeInTheDocument()
  })

  it('shows the backend message when rate limited', async () => {
    vi.mocked(playerApi.submit).mockRejectedValue(new ApiError(429, 'rate_limited', '提交过于频繁'))
    renderPage()
    fireEvent.change(await screen.findByLabelText('提交 Flag'), { target: { value: 'flag{x}' } })
    fireEvent.click(screen.getByRole('button', { name: '提交' }))
    expect(await screen.findByText('提交过于频繁')).toBeInTheDocument()
  })

  it('points a team-less player at the team page', async () => {
    vi.mocked(playerApi.team).mockResolvedValue({ team: null })
    renderPage()
    expect(await screen.findByText('先去创建或加入队伍')).toBeInTheDocument()
  })

  it('submits a batch and shows per-line results', async () => {
    vi.mocked(playerApi.submitBatch).mockResolvedValue({
      results: [
        { accepted: true, points: 50, round_seq: 1 },
        { accepted: false, points: 0, round_seq: 1, code: 'not_found', message: 'Flag 不存在' },
      ],
    })
    renderPage()
    fireEvent.change(await screen.findByLabelText('批量提交'), {
      target: { value: 'flag{a}\nflag{b}' },
    })
    fireEvent.click(screen.getByRole('button', { name: '批量提交' }))
    await waitFor(() =>
      expect(playerApi.submitBatch).toHaveBeenCalledWith(['flag{a}', 'flag{b}']),
    )
    expect(await screen.findByText('Flag 不存在')).toBeInTheDocument()
  })

  it('offers self reset only when the rules allow it', async () => {
    vi.mocked(playerApi.event).mockResolvedValue({
      ...event,
      rules: { show_own_flag: true, self_reset: 'cooldown' },
    } as never)
    vi.mocked(playerApi.selfReset).mockResolvedValue({ gamebox_id: 9, host_port: 31001, port_changed: false })
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: '重置我的 shop' }))
    await waitFor(() => expect(playerApi.selfReset).toHaveBeenCalledWith(9))
  })
})
```

- [ ] **Step 2: 运行测试确认失败**

```bash
pnpm -C web test -- PlayPage
```

Expected: FAIL（组件不存在）。

- [ ] **Step 3: 实现**

`web/src/pages/play/PlayPage.tsx`：

```tsx
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Link } from '@tanstack/react-router'
import { Badge } from '@/components/ui/badge'
import { Button, buttonVariants } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { ApiError } from '@/lib/api'
import { playerApi } from '@/lib/player'
import type { BatchSubmissionResult, SubmitResult } from '@/lib/types'
import { PlayPageShell } from './PageShell'
import { useRequireLogin } from './useRequireLogin'

function errorText(error: unknown): string {
  if (error instanceof ApiError) return error.message
  return '操作失败，请稍后重试。'
}

export function PlayPage() {
  const me = useRequireLogin()
  const queryClient = useQueryClient()
  const [flag, setFlag] = useState('')
  const [lastResult, setLastResult] = useState<SubmitResult | null>(null)
  const [batchText, setBatchText] = useState('')
  const [batchResults, setBatchResults] = useState<BatchSubmissionResult[]>([])

  const eventQuery = useQuery({ queryKey: ['player-event'], queryFn: playerApi.event, retry: false })
  const teamQuery = useQuery({ queryKey: ['player-team'], queryFn: playerApi.team, retry: false })
  const team = teamQuery.data?.team ?? null
  const approved = team?.status === 'approved'
  const event = eventQuery.data
  const gameboxesQuery = useQuery({
    queryKey: ['player-gameboxes'],
    queryFn: playerApi.gameboxes,
    enabled: approved,
  })
  const submissionsQuery = useQuery({
    queryKey: ['player-submissions'],
    queryFn: playerApi.submissions,
    enabled: approved,
  })
  const bulletinsQuery = useQuery({
    queryKey: ['player-bulletins', event?.id],
    queryFn: () => playerApi.bulletins(event!.id),
    enabled: Boolean(event),
  })

  const submit = useMutation({
    mutationFn: () => playerApi.submit(flag.trim()),
    onSuccess: async (result) => {
      setFlag('')
      setLastResult(result)
      await queryClient.invalidateQueries({ queryKey: ['player-submissions'] })
    },
  })
  const batchSubmit = useMutation({
    mutationFn: () =>
      playerApi.submitBatch(
        batchText
          .split('\n')
          .map((line) => line.trim())
          .filter((line) => line.length > 0),
      ),
    onSuccess: async (data) => {
      setBatchResults(data.results)
      setBatchText('')
      await queryClient.invalidateQueries({ queryKey: ['player-submissions'] })
    },
  })
  const resetBox = useMutation({
    mutationFn: (gameboxId: number) => playerApi.selfReset(gameboxId),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['player-gameboxes'] })
    },
  })

  if (me.isLoading || eventQuery.isLoading) {
    return <PlayPageShell title="我的比赛"><p className="text-slate-400">加载中…</p></PlayPageShell>
  }
  if (!event) {
    return (
      <PlayPageShell title="我的比赛">
        <p className="text-slate-400">当前没有可参与的赛事，请等待主办方开放报名。</p>
      </PlayPageShell>
    )
  }

  if (!team) {
    return (
      <PlayPageShell title={event.name} subtitle="报名阶段">
        <Card>
          <CardContent className="space-y-3 pt-6">
            <p className="text-slate-300">你还没有队伍。</p>
            <Link to="/play/team" className={buttonVariants()}>
              先去创建或加入队伍
            </Link>
          </CardContent>
        </Card>
      </PlayPageShell>
    )
  }

  return (
    <PlayPageShell
      title={event.name}
      subtitle={`队伍 ${team.name} · 赛事 ${event.status}${event.end_at ? ` · 截止 ${new Date(event.end_at).toLocaleString('zh-CN')}` : ''}`}
      actions={<Badge variant={approved ? 'success' : 'warning'}>{approved ? '已批准' : '待审核'}</Badge>}
    >
      {bulletinsQuery.data && bulletinsQuery.data.bulletins.length > 0 ? (
        <Card>
          <CardHeader><CardTitle>赛事公告</CardTitle></CardHeader>
          <CardContent className="space-y-2">
            {bulletinsQuery.data.bulletins.slice(0, 3).map((item) => (
              <div key={item.id}>
                <p className="text-sm font-medium">{item.title}</p>
                <p className="text-xs text-slate-400">{item.body}</p>
              </div>
            ))}
          </CardContent>
        </Card>
      ) : null}
      {!approved ? (
        <Card><CardContent className="pt-6 text-sm text-amber-300">队伍尚未通过审核，暂时不能提交 Flag。</CardContent></Card>
      ) : null}

      {approved ? (
        <Card>
          <CardHeader><CardTitle>我的靶机</CardTitle></CardHeader>
          <CardContent className="space-y-3">
            {(gameboxesQuery.data?.gameboxes ?? []).map((box) => (
              <div key={box.id} className="rounded-lg border border-white/10 p-3">
                <div className="flex items-center justify-between gap-3">
                  <span className="font-medium">{box.target_name}</span>
                  <div className="flex items-center gap-2">
                    <Badge variant={box.status === 'running' ? 'success' : 'warning'}>{box.status}</Badge>
                    {event.rules.self_reset === 'cooldown' ? (
                      <Button
                        variant="outline"
                        size="xs"
                        aria-label={`重置我的 ${box.target_name}`}
                        disabled={resetBox.isPending}
                        onClick={() => resetBox.mutate(box.id)}
                      >
                        重置
                      </Button>
                    ) : null}
                  </div>
                </div>
                <p className="mt-1 text-xs text-slate-400">
                  {box.host_port ? `端口 ${box.host_port}` : '等待分配端口'}
                </p>
                {box.flag ? (
                  <p className="mt-2 break-all rounded bg-white/5 px-2 py-1 font-mono text-xs text-cyan-200">
                    {box.flag}
                  </p>
                ) : null}
              </div>
            ))}
            {gameboxesQuery.data?.gameboxes.length === 0 ? (
              <p className="text-sm text-slate-500">靶机尚未就绪。</p>
            ) : null}
            {resetBox.error ? <p className="text-sm text-red-400">{errorText(resetBox.error)}</p> : null}
          </CardContent>
        </Card>
      ) : null}

      {approved ? (
        <Card>
          <CardHeader><CardTitle>提交 Flag</CardTitle></CardHeader>
          <CardContent className="space-y-3">
            <div className="space-y-1">
              <Label htmlFor="submit-flag">提交 Flag</Label>
              <div className="flex gap-2">
                <Input
                  id="submit-flag"
                  value={flag}
                  onChange={(e) => setFlag(e.target.value)}
                  placeholder="flag{...}"
                  autoComplete="off"
                />
                <Button
                  disabled={!flag.trim() || submit.isPending}
                  onClick={() => submit.mutate()}
                >
                  提交
                </Button>
              </div>
            </div>
            {submit.error ? <p className="text-sm text-red-400">{errorText(submit.error)}</p> : null}
            {lastResult ? (
              <p className="text-sm text-emerald-300">
                {lastResult.points > 0
                  ? `得分 +${lastResult.points}（第 ${lastResult.round_seq} 回合）`
                  : `已接受，本回合结束时按 split 规则结算（第 ${lastResult.round_seq} 回合）`}
              </p>
            ) : null}
          </CardContent>
        </Card>
      ) : null}

      {approved ? (
        <Card>
          <CardHeader><CardTitle>批量提交</CardTitle></CardHeader>
          <CardContent className="space-y-2">
            <Label htmlFor="batch-flags">批量提交</Label>
            <Textarea
              id="batch-flags"
              value={batchText}
              onChange={(e) => setBatchText(e.target.value)}
              placeholder="每行一个 Flag"
            />
            <Button
              disabled={!batchText.trim() || batchSubmit.isPending}
              onClick={() => batchSubmit.mutate()}
            >
              批量提交
            </Button>
            {batchSubmit.error ? <p className="text-sm text-red-400">{errorText(batchSubmit.error)}</p> : null}
            {batchResults.length > 0 ? (
              <ul className="space-y-1 text-sm">
                {batchResults.map((result, index) => (
                  <li key={index} className={result.accepted ? 'text-emerald-300' : 'text-red-400'}>
                    第 {index + 1} 行：{result.accepted ? `+${result.points}` : result.message ?? result.code}
                  </li>
                ))}
              </ul>
            ) : null}
          </CardContent>
        </Card>
      ) : null}

      {approved ? (
        <Card>
          <CardHeader><CardTitle>最近提交</CardTitle></CardHeader>
          <CardContent className="space-y-2">
            {(submissionsQuery.data?.submissions ?? []).slice(0, 10).map((item) => (
              <div key={item.id} className="flex items-center justify-between gap-3 text-sm">
                <span className="truncate">
                  第 {item.round_seq} 回合 · {item.target_name} / {item.victim_team_name}
                </span>
                <span className={item.is_valid ? 'font-mono text-emerald-300' : 'font-mono text-slate-500'}>
                  {item.is_valid ? `+${item.points}` : item.reason || '无效'}
                </span>
              </div>
            ))}
            {submissionsQuery.data?.submissions.length === 0 ? (
              <p className="text-sm text-slate-500">还没有提交记录。</p>
            ) : null}
          </CardContent>
        </Card>
      ) : null}
    </PlayPageShell>
  )
}
```

- [ ] **Step 4: 运行测试**

```bash
pnpm -C web test -- PlayPage
```

Expected: PASS。

- [ ] **Step 5: 注册路由、首页跳转与导航**

`web/src/router.tsx`：

```tsx
import { PlayPage } from './pages/play/PlayPage'

const playRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/play',
  component: PlayPage,
})
```

加入 `routeTree.addChildren([...])`。`HomeRedirect` 的最终跳转改成：

```tsx
  if (!me.data) {
    return <Navigate to="/login" />
  }
  return me.data.user.role === 'platform_admin' ? <Navigate to="/admin" /> : <Navigate to="/play" />
```

`web/src/components/AppShell.tsx` 导航加：

```tsx
            <Link to="/play" className={navLinkClass}>
              我的比赛
            </Link>
            <Link to="/play/team" className={navLinkClass}>
              我的队伍
            </Link>
```

- [ ] **Step 6: 提交**

```bash
git add web/src
git commit -m "feat: add player dashboard"
```

---

### Task 5: 选手端实时榜单页

**Files:**
- Create: `web/src/pages/play/PlayScoreboardPage.tsx`
- Test: `web/src/pages/play/PlayScoreboardPage.test.tsx`

**Interfaces:**
- Consumes: `playerApi.event`、`connectRealtime`/`wsURL`、`applyMessage`/`initialScreenState`（`web/src/pages/screen/state.ts`）、`RoundClock`。
- Produces: `/play/scoreboard` 页面。

- [ ] **Step 1: 写失败测试**

`web/src/pages/play/PlayScoreboardPage.test.tsx`：

```tsx
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { playerApi } from '@/lib/player'
import type { RealtimeMessage } from '@/lib/types'
import { PlayScoreboardPage } from './PlayScoreboardPage'

vi.mock('@/lib/auth', () => ({
  useMe: () => ({
    isSuccess: true,
    data: { user: { id: 1, username: 'player', role: 'user' }, csrf_token: '' },
  }),
}))
vi.mock('@/lib/player', () => ({ playerApi: { event: vi.fn() } }))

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
      <PlayScoreboardPage />
    </QueryClientProvider>,
  )
}

describe('PlayScoreboardPage', () => {
  beforeEach(() => {
    FakeSocket.instances = []
    vi.stubGlobal('WebSocket', FakeSocket)
    vi.mocked(playerApi.event).mockResolvedValue({
      id: 7, name: 'Demo', status: 'running', round_duration_seconds: 300,
      rules: {}, flag_format: 'flag', description: '',
      registration_mode: 'closed', start_at: null, end_at: null,
    } as never)
  })

  it('renders the live scoreboard and round from the websocket', async () => {
    renderPage()
    await waitFor(() => expect(FakeSocket.instances).toHaveLength(1))
    const socket = FakeSocket.instances[0]!
    expect(socket.url).toContain('event_id=7')
    expect(socket.url).not.toContain('gameboxes')
    act(() => {
      socket.onopen?.()
      socket.emit({
        type: 'snapshot', topic: 'scoreboard', seq: 1, at: '',
        data: {
          round_seq: 2, mode: 'fixed',
          scores: [{ team_id: 1, team_name: 'Blue', live_attack: 100, live_total: 1100, rank: 1 }],
          history: [],
        },
      })
      socket.emit({
        type: 'snapshot', topic: 'round', seq: 1, at: '',
        data: {
          event_status: 'running',
          round: { id: 2, seq: 2, status: 'running', started_at: null, ended_at: null, paused_at: null },
        },
      })
    })
    expect(await screen.findByText('Blue')).toBeInTheDocument()
    expect(screen.getByText('1100')).toBeInTheDocument()
    expect(screen.getByText(/第 2 回合/)).toBeInTheDocument()
  })
})
```

- [ ] **Step 2: 运行测试确认失败**

```bash
pnpm -C web test -- PlayScoreboardPage
```

Expected: FAIL（组件不存在）。

- [ ] **Step 3: 实现**

`web/src/pages/play/PlayScoreboardPage.tsx`：

```tsx
import { useEffect, useReducer } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { playerApi } from '@/lib/player'
import { connectRealtime, wsURL } from '@/lib/realtime'
import type { RealtimeTopic } from '@/lib/types'
import { RoundClock } from '@/pages/screen/RoundClock'
import { applyMessage, initialScreenState } from '@/pages/screen/state'
import { PlayPageShell } from './PageShell'
import { useRequireLogin } from './useRequireLogin'

const playerTopics: RealtimeTopic[] = ['scoreboard', 'round', 'bulletins']

export function PlayScoreboardPage() {
  const me = useRequireLogin()
  const [state, dispatch] = useReducer(applyMessage, initialScreenState)
  const eventQuery = useQuery({ queryKey: ['player-event'], queryFn: playerApi.event, retry: false })
  const event = eventQuery.data

  useEffect(() => {
    if (!event) return
    const client = connectRealtime({
      url: wsURL(event.id, playerTopics),
      onMessage: (msg) => dispatch(msg),
    })
    return () => client.close()
  }, [event?.id])

  if (me.isLoading || eventQuery.isLoading) {
    return <PlayPageShell title="实时榜单"><p className="text-slate-400">加载中…</p></PlayPageShell>
  }
  if (!event) {
    return <PlayPageShell title="实时榜单"><p className="text-slate-400">当前没有可参与的赛事。</p></PlayPageShell>
  }

  return (
    <PlayPageShell title="实时榜单" subtitle={event.name}>
      <RoundClock round={state.round.round} eventStatus={state.round.event_status} />
      <Card>
        <CardHeader><CardTitle>排名</CardTitle></CardHeader>
        <CardContent>
          <table className="w-full text-sm">
            <thead>
              <tr className="text-left text-xs text-slate-500">
                <th className="py-2">#</th>
                <th>队伍</th>
                <th className="text-right">攻击</th>
                <th className="text-right">总分</th>
              </tr>
            </thead>
            <tbody>
              {state.scoreboard.scores.map((row) => (
                <tr key={row.team_id} className="border-t border-white/10">
                  <td className="py-2 font-mono text-slate-500">{row.rank}</td>
                  <td>{row.team_name}</td>
                  <td className="text-right font-mono text-cyan-300">+{row.live_attack}</td>
                  <td className="text-right font-mono font-semibold">{row.live_total}</td>
                </tr>
              ))}
            </tbody>
          </table>
          {state.scoreboard.scores.length === 0 ? (
            <p className="py-6 text-center text-slate-500">等待第一回合开始</p>
          ) : null}
        </CardContent>
      </Card>
      {state.bulletins.length > 0 ? (
        <Card>
          <CardHeader><CardTitle>赛事公告</CardTitle></CardHeader>
          <CardContent className="space-y-2">
            {state.bulletins.slice(0, 3).map((item) => (
              <div key={item.id}>
                <p className="text-sm font-medium">{item.title}</p>
                <p className="text-xs text-slate-400">{item.body}</p>
              </div>
            ))}
          </CardContent>
        </Card>
      ) : null}
    </PlayPageShell>
  )
}
```

- [ ] **Step 4: 运行测试**

```bash
pnpm -C web test -- PlayScoreboardPage
```

Expected: PASS。

- [ ] **Step 5: 注册路由**

`web/src/router.tsx`：

```tsx
import { PlayScoreboardPage } from './pages/play/PlayScoreboardPage'

const playScoreboardRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/play/scoreboard',
  component: PlayScoreboardPage,
})
```

加入 `routeTree.addChildren([...])`。同时在 `AppShell.tsx` 导航加：

```tsx
            <Link to="/play/scoreboard" className={navLinkClass}>
              实时榜单
            </Link>
```

- [ ] **Step 6: 提交**

```bash
git add web/src/pages/play web/src/router.tsx web/src/components/AppShell.tsx
git commit -m "feat: add player live scoreboard"
```

---

### Task 6: 运维台外壳、总览与实时流

**Files:**
- Modify: `web/src/lib/types.ts`
- Create: `web/src/lib/console.ts`
- Create: `web/src/pages/admin/EventLivePage.tsx`
- Test: `web/src/pages/admin/EventLivePage.test.tsx`
- Modify: `web/src/router.tsx`
- Modify: `web/src/pages/admin/EventDetailPage.tsx`

**Interfaces:**
- Produces:
  - `consoleApi.overview/gameboxes/reset/reconcile/provision/rounds/recompute/adjustments/createAdjustment/bulletins/createBulletin/updateBulletin/publishBulletin/deleteBulletin`
  - 类型 `GameboxView`、`RoundView`、`AdjustmentView`、`AdminBulletin`、`Overview`
  - 路由 `/admin/events/$eventId/live`
- 页面状态：`useEventRole`；`canOperate = role !== 'none'`（含 referee），`canAdmin = role === 'platform_admin' || role === 'admin'`。

- [ ] **Step 1: 类型与客户端**

`web/src/lib/types.ts` 追加：

```ts
export type GameboxView = {
  id: number
  event_id: number
  team_id: number
  team_name: string
  target_id: number
  target_name: string
  internal_port: number
  container_id?: string
  host_port?: number
  status: 'pending' | 'creating' | 'running' | 'stopped' | 'error' | 'removed'
  last_error?: string
  created_at: string
  updated_at: string
}

export type RoundView = {
  id: number
  event_id: number
  seq: number
  status: 'scheduled' | 'running' | 'settling' | 'settled' | 'aborted'
  planned_start_at: string
  started_at: string | null
  ended_at: string | null
  paused_at: string | null
}

export type AdjustmentView = {
  id: number
  event_id: number
  team_id: number
  round_id: number
  points: number
  reason: string
  created_by: number | null
  created_at: string
}

export type AdminBulletin = {
  id: number
  event_id: number
  title: string
  body: string
  severity: 'info' | 'warning' | 'critical'
  published_at: string | null
  created_at: string
  updated_at: string
}

export type Overview = {
  event_id: number
  event_status: EventStatus
  round: RoundInfo | null
  gameboxes: { pending: number; creating: number; running: number; stopped: number; error: number; removed: number; total: number }
  checks: { ok: number; mumble: number; down: number; error: number; total: number }
  submissions: { total: number; last_minute: number }
}
```

`web/src/lib/console.ts`：

```ts
import { api } from './api'
import type {
  AdjustmentView, AdminBulletin, GameboxView, Overview, RoundView,
} from './types'

export const consoleApi = {
  overview: (eventId: number) => api<{ overview: Overview }>(`/admin/events/${eventId}/overview`),
  gameboxes: (eventId: number) =>
    api<{ gameboxes: GameboxView[]; counts: Record<string, number> }>(`/admin/events/${eventId}/gameboxes`),
  reset: (gameboxId: number) =>
    api<{ gamebox_id: number; host_port: number; port_changed: boolean }>(`/admin/gameboxes/${gameboxId}/reset`, {
      method: 'POST',
    }),
  reconcile: (eventId: number) =>
    api<{ checked: number; running: number; stopped: number; missing: number; errors: number }>(
      `/admin/events/${eventId}/gameboxes/reconcile`,
      { method: 'POST' },
    ),
  provision: (eventId: number) =>
    api<{ job_id: number; status: string }>(`/admin/events/${eventId}/gameboxes/provision`, { method: 'POST' }),
  rounds: (eventId: number) => api<{ rounds: RoundView[] }>(`/admin/events/${eventId}/rounds`),
  recompute: (eventId: number, seq: number) =>
    api<{ rounds: number }>(`/admin/events/${eventId}/rounds/${seq}/recompute`, { method: 'POST' }),
  adjustments: (eventId: number, seq: number) =>
    api<{ adjustments: AdjustmentView[] }>(`/admin/events/${eventId}/rounds/${seq}/adjustments`),
  createAdjustment: (body: { event_id: number; team_id: number; round_id: number; points: number; reason: string }) =>
    api<{ adjustment: AdjustmentView; recompute_required: boolean }>('/admin/score-adjustments', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  bulletins: (eventId: number) => api<{ bulletins: AdminBulletin[] }>(`/admin/events/${eventId}/bulletins`),
  createBulletin: (
    eventId: number,
    body: { title: string; body: string; severity: AdminBulletin['severity']; published: boolean },
  ) =>
    api<{ bulletin: AdminBulletin }>(`/admin/events/${eventId}/bulletins`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  updateBulletin: (
    eventId: number,
    bulletinId: number,
    body: { title: string; body: string; severity: AdminBulletin['severity'] },
  ) =>
    api<{ bulletin: AdminBulletin }>(`/admin/events/${eventId}/bulletins/${bulletinId}`, {
      method: 'PATCH',
      body: JSON.stringify(body),
    }),
  publishBulletin: (eventId: number, bulletinId: number) =>
    api<{ bulletin: AdminBulletin }>(`/admin/events/${eventId}/bulletins/${bulletinId}/publish`, {
      method: 'POST',
    }),
  deleteBulletin: (eventId: number, bulletinId: number) =>
    api<void>(`/admin/events/${eventId}/bulletins/${bulletinId}`, { method: 'DELETE' }),
}
```

- [ ] **Step 2: 写页面测试**

`web/src/pages/admin/EventLivePage.test.tsx`：

```tsx
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { consoleApi } from '@/lib/console'
import type { RealtimeMessage } from '@/lib/types'
import { EventLivePage } from './EventLivePage'

const realtime = vi.hoisted(() => ({
  handler: null as ((msg: RealtimeMessage) => void) | null,
}))
const auth = vi.hoisted(() => ({ role: 'admin' as 'admin' | 'referee' | 'none' }))

vi.mock('@tanstack/react-router', () => ({
  useParams: () => ({ eventId: '7' }),
}))
vi.mock('@/lib/eventRole', () => ({
  useEventRole: () => ({ role: auth.role, isLoading: false }),
}))
vi.mock('@/lib/console', () => ({
  consoleApi: {
    overview: vi.fn(),
    gameboxes: vi.fn(),
    reset: vi.fn(),
    reconcile: vi.fn(),
    provision: vi.fn(),
    rounds: vi.fn(),
    recompute: vi.fn(),
    adjustments: vi.fn(),
    createAdjustment: vi.fn(),
    bulletins: vi.fn(),
    createBulletin: vi.fn(),
    updateBulletin: vi.fn(),
    publishBulletin: vi.fn(),
    deleteBulletin: vi.fn(),
  },
}))
vi.mock('@/lib/realtime', () => ({
  wsURL: () => '/api/ws?event_id=7&topics=all',
  connectRealtime: ({ onMessage }: { onMessage: (msg: RealtimeMessage) => void }) => {
    realtime.handler = onMessage
    return { close: () => {} }
  },
}))

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <EventLivePage />
    </QueryClientProvider>,
  )
}

describe('EventLivePage', () => {
  beforeEach(() => {
    auth.role = 'admin'
    realtime.handler = null
    vi.mocked(consoleApi.overview).mockResolvedValue({
      overview: {
        event_id: 7, event_status: 'running',
        round: { id: 2, seq: 3, status: 'running', started_at: null, ended_at: null, paused_at: null },
        gameboxes: { pending: 0, creating: 0, running: 5, stopped: 1, error: 0, removed: 0, total: 6 },
        checks: { ok: 4, mumble: 1, down: 1, error: 0, total: 6 },
        submissions: { total: 42, last_minute: 3 },
      },
    })
    vi.mocked(consoleApi.gameboxes).mockResolvedValue({ gameboxes: [], counts: {} })
    vi.mocked(consoleApi.rounds).mockResolvedValue({ rounds: [] })
    vi.mocked(consoleApi.adjustments).mockResolvedValue({ adjustments: [] })
    vi.mocked(consoleApi.bulletins).mockResolvedValue({ bulletins: [] })
  })

  it('renders overview counts and the live round', async () => {
    renderPage()
    expect(await screen.findByText('5 / 6')).toBeInTheDocument()
    expect(screen.getByText('42')).toBeInTheDocument()
    expect(screen.getByText('3')).toBeInTheDocument()
    await waitFor(() => expect(realtime.handler).not.toBeNull())
    act(() => {
      realtime.handler!({
        type: 'snapshot', topic: 'round', seq: 1, at: '',
        data: {
          event_status: 'running',
          round: { id: 2, seq: 3, status: 'running', started_at: null, ended_at: null, paused_at: null },
        },
      })
    })
    await waitFor(() => expect(screen.getByText(/第 3 回合/)).toBeInTheDocument())
  })

  it('blocks non-staff and labels referees as operators', async () => {
    auth.role = 'none'
    const first = renderPage()
    expect(await screen.findByText('无权访问')).toBeInTheDocument()
    first.unmount()

    auth.role = 'referee'
    renderPage()
    expect(await screen.findByText(/· 裁判/)).toBeInTheDocument()
  })
})
```

- [ ] **Step 3: 运行测试确认失败**

```bash
pnpm -C web test -- EventLivePage
```

Expected: FAIL（组件不存在）。

- [ ] **Step 4: 实现外壳**

`web/src/pages/admin/EventLivePage.tsx`：

```tsx
import { useEffect, useReducer } from 'react'
import { useParams } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { Badge } from '@/components/ui/badge'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { consoleApi } from '@/lib/console'
import { useEventRole } from '@/lib/eventRole'
import { connectRealtime, wsURL } from '@/lib/realtime'
import type { RealtimeTopic } from '@/lib/types'
import { RoundClock } from '@/pages/screen/RoundClock'
import { applyMessage, initialScreenState } from '@/pages/screen/state'

const staffTopics: RealtimeTopic[] = ['scoreboard', 'gameboxes', 'submissions', 'bulletins', 'round']

export function EventLivePage() {
  const { eventId } = useParams({ from: '/admin/events/$eventId/live' })
  const id = Number(eventId)
  const role = useEventRole(id)
  const canOperate = role.role !== 'none'
  const canAdmin = role.role === 'platform_admin' || role.role === 'admin'
  const [state, dispatch] = useReducer(applyMessage, initialScreenState)

  const overview = useQuery({
    queryKey: ['console-overview', id],
    queryFn: () => consoleApi.overview(id),
    enabled: id > 0,
    refetchInterval: 5000,
    retry: false,
  })

  useEffect(() => {
    if (id <= 0) return
    const client = connectRealtime({
      url: wsURL(id, staffTopics),
      onMessage: (msg) => dispatch(msg),
    })
    return () => client.close()
  }, [id])

  if (role.isLoading) {
    return <p className="text-slate-400">正在确认权限…</p>
  }
  if (role.role === 'none') {
    return (
      <section className="space-y-3">
        <h1 className="text-2xl font-semibold">无权访问</h1>
        <p className="text-sm text-slate-400">只有平台管理员或该赛事的 Staff 可以打开实时运维台。</p>
      </section>
    )
  }

  const data = overview.data?.overview
  return (
    <section className="space-y-5">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold">实时运维台</h1>
          <p className="mt-1 text-sm text-slate-400">
            赛事 #{id}
            {data ? ` · ${data.event_status}` : ''}
            {role.role === 'referee' ? ' · 裁判' : canAdmin ? ' · 管理员' : ''}
          </p>
        </div>
        <Badge variant="warning">{role.role === 'referee' ? '裁判' : '管理员'}</Badge>
      </header>

      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <Card><CardHeader><CardTitle className="text-sm text-slate-400">靶机运行</CardTitle></CardHeader>
          <CardContent className="text-2xl font-semibold">
            {data ? `${data.gameboxes.running} / ${data.gameboxes.total}` : '—'}
          </CardContent>
        </Card>
        <Card><CardHeader><CardTitle className="text-sm text-slate-400">检查正常</CardTitle></CardHeader>
          <CardContent className="text-2xl font-semibold">
            {data ? `${data.checks.ok} / ${data.checks.total}` : '—'}
          </CardContent>
        </Card>
        <Card><CardHeader><CardTitle className="text-sm text-slate-400">有效提交</CardTitle></CardHeader>
          <CardContent className="text-2xl font-semibold">{data ? data.submissions.total : '—'}</CardContent>
        </Card>
        <Card><CardHeader><CardTitle className="text-sm text-slate-400">最近 1 分钟</CardTitle></CardHeader>
          <CardContent className="text-2xl font-semibold">{data ? data.submissions.last_minute : '—'}</CardContent>
        </Card>
      </div>

      <div className="grid gap-4 lg:grid-cols-2">
        <RoundClock round={state.round.round} eventStatus={state.round.event_status} />
        <Card>
          <CardHeader><CardTitle>实时排名</CardTitle></CardHeader>
          <CardContent>
            {state.scoreboard.scores.slice(0, 5).map((row) => (
              <div key={row.team_id} className="flex items-center justify-between border-t border-white/5 py-2 text-sm">
                <span>{row.rank}. {row.team_name}</span>
                <span className="font-mono">{row.live_total}</span>
              </div>
            ))}
            {state.scoreboard.scores.length === 0 ? (
              <p className="text-sm text-slate-500">等待实时分数</p>
            ) : null}
          </CardContent>
        </Card>
      </div>

      <Card>
        <CardHeader><CardTitle>攻击动态</CardTitle></CardHeader>
        <CardContent className="space-y-1">
          {state.submissions.slice(0, 10).map((item) => (
            <div key={item.id} className="flex items-center justify-between text-sm">
              <span className="truncate">{item.submitter_team_name} → {item.victim_team_name} / {item.target_name}</span>
              <span className="font-mono text-emerald-300">+{item.points}</span>
            </div>
          ))}
          {state.submissions.length === 0 ? (
            <p className="text-sm text-slate-500">暂无提交</p>
          ) : null}
        </CardContent>
      </Card>
    </section>
  )
}
```

本任务只做外壳与总览；实例矩阵、回合操作、公告在 Task 7–9 挂到本页。

- [ ] **Step 5: 路由与入口**

`router.tsx`：

```tsx
import { EventLivePage } from './pages/admin/EventLivePage'

const eventLiveRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/admin/events/$eventId/live',
  component: EventLivePage,
})
```

加入 `routeTree.addChildren([...])`。

`EventDetailPage.tsx` 在标题旁加入：

```tsx
<Link
  to="/admin/events/$eventId/live"
  params={{ eventId: String(event.id) }}
  className="text-sm text-cyan-300 hover:underline"
>
  进入实时运维台 →
</Link>
```

- [ ] **Step 6: 运行测试与构建**

```bash
pnpm -C web test -- EventLivePage
pnpm -C web build
```

Expected: PASS、构建通过。

- [ ] **Step 7: 提交**

```bash
git add web/src
git commit -m "feat: add live ops console shell"
```

---

### Task 7: 实例矩阵与靶机操作

**Files:**
- Create: `web/src/pages/admin/InstanceMatrix.tsx`
- Test: `web/src/pages/admin/InstanceMatrix.test.tsx`
- Modify: `web/src/pages/admin/EventLivePage.tsx`
- Modify: `web/src/pages/admin/EventLivePage.test.tsx`

**Interfaces:**
- `InstanceMatrix` props：`{ boxes: GameboxView[]; checks: Record<number, CheckState>; canReset: boolean; pendingId: number|null; onReset: (id:number)=>void }`
- 页面新增 `consoleApi.gameboxes/reset/reconcile/provision` 的查询与 mutation。

- [ ] **Step 1: 写组件测试**

`web/src/pages/admin/InstanceMatrix.test.tsx`：

```tsx
import { render, screen, fireEvent } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { InstanceMatrix } from './InstanceMatrix'
import type { GameboxView } from '@/lib/types'

function box(overrides: Partial<GameboxView>): GameboxView {
  return {
    id: 1, event_id: 7, team_id: 1, team_name: 'Blue', target_id: 10, target_name: 'shop',
    internal_port: 80, status: 'running', created_at: '', updated_at: '',
    ...overrides,
  }
}

describe('InstanceMatrix', () => {
  it('renders team × target cells with check state and resets a box', () => {
    const onReset = vi.fn()
    render(
      <InstanceMatrix
        boxes={[box({ id: 9 }), box({ id: 10, team_id: 2, team_name: 'Red', status: 'error' })]}
        checks={{ 9: { gamebox_id: 9, status: 'ok', checked_at: '' } }}
        canReset
        pendingId={null}
        onReset={onReset}
      />,
    )
    expect(screen.getByTestId('cell-1-10').getAttribute('title')).toContain('ok')
    fireEvent.click(screen.getByRole('button', { name: '重置 Blue shop' }))
    expect(onReset).toHaveBeenCalledWith(9)
  })

  it('hides reset when canReset is false', () => {
    render(
      <InstanceMatrix
        boxes={[box({ id: 9 })]}
        checks={{}}
        canReset={false}
        pendingId={null}
        onReset={() => {}}
      />,
    )
    expect(screen.queryByRole('button', { name: '重置 Blue shop' })).not.toBeInTheDocument()
  })
})
```

- [ ] **Step 2: 运行测试确认失败**

```bash
pnpm -C web test -- InstanceMatrix
```

Expected: FAIL（组件不存在）。

- [ ] **Step 3: 实现矩阵**

`web/src/pages/admin/InstanceMatrix.tsx`：

```tsx
import { Button } from '@/components/ui/button'
import type { CheckState, GameboxView } from '@/lib/types'

const tone: Record<string, string> = {
  running: 'bg-emerald-500/80',
  stopped: 'bg-slate-600/80',
  error: 'bg-red-600/80',
  pending: 'bg-amber-500/70',
  creating: 'bg-amber-400/70',
  removed: 'bg-slate-800/80',
}

const checkTone: Record<string, string> = {
  ok: 'ring-2 ring-emerald-300',
  mumble: 'ring-2 ring-amber-300',
  down: 'ring-2 ring-red-400',
  error: 'ring-2 ring-red-600',
}

export function InstanceMatrix({
  boxes,
  checks,
  canReset,
  pendingId,
  onReset,
}: {
  boxes: GameboxView[]
  checks: Record<number, CheckState>
  canReset: boolean
  pendingId: number | null
  onReset: (id: number) => void
}) {
  const teams = Array.from(new Map(boxes.map((b) => [b.team_id, b.team_name])).entries())
  const targets = Array.from(new Map(boxes.map((b) => [b.target_id, b.target_name])).entries())
  const byKey = new Map(boxes.map((b) => [`${b.team_id}:${b.target_id}`, b]))

  return (
    <div className="overflow-x-auto">
      <div
        className="grid min-w-[36rem] gap-1"
        style={{ gridTemplateColumns: `8rem repeat(${targets.length}, minmax(7rem, 1fr))` }}
      >
        <span />
        {targets.map(([id, name]) => (
          <span key={id} className="truncate px-1 text-center text-xs text-slate-500">{name}</span>
        ))}
        {teams.map(([teamID, teamName]) => (
          <div key={teamID} className="contents">
            <span className="truncate py-1 text-sm text-slate-300">{teamName}</span>
            {targets.map(([targetID]) => {
              const item = byKey.get(`${teamID}:${targetID}`)
              if (!item) {
                return <span key={targetID} className="h-14 rounded bg-slate-800/40" />
              }
              const check = checks[item.id]
              return (
                <div key={targetID} className="space-y-1 rounded border border-white/10 p-1">
                  <span
                    data-testid={`cell-${teamID}-${targetID}`}
                    title={`${teamName} / ${item.target_name}: ${item.status}${check ? ` / ${check.status}` : ''}`}
                    className={`block h-6 rounded ${tone[item.status] ?? 'bg-slate-700'} ${check ? checkTone[check.status] ?? '' : ''}`}
                  />
                  {canReset ? (
                    <Button
                      size="xs"
                      variant="outline"
                      aria-label={`重置 ${teamName} ${item.target_name}`}
                      disabled={pendingId === item.id}
                      onClick={() => onReset(item.id)}
                    >
                      重置
                    </Button>
                  ) : null}
                </div>
              )
            })}
          </div>
        ))}
      </div>
      {boxes.length === 0 ? <p className="text-sm text-slate-500">还没有实例。</p> : null}
    </div>
  )
}
```

- [ ] **Step 4: 接入页面**

`EventLivePage.tsx` 增加 imports 与状态：

```tsx
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Button } from '@/components/ui/button'
import { InstanceMatrix } from './InstanceMatrix'
```

组件内：

```tsx
  const queryClient = useQueryClient()
  const boxesQuery = useQuery({
    queryKey: ['console-gameboxes', id],
    queryFn: () => consoleApi.gameboxes(id),
    enabled: id > 0,
    refetchInterval: 10_000,
    retry: false,
  })
  const refreshInstances = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ['console-gameboxes', id] }),
      queryClient.invalidateQueries({ queryKey: ['console-overview', id] }),
    ])
  }
  const reset = useMutation({ mutationFn: (gameboxId: number) => consoleApi.reset(gameboxId), onSuccess: refreshInstances })
  const reconcile = useMutation({ mutationFn: () => consoleApi.reconcile(id), onSuccess: refreshInstances })
  const provision = useMutation({ mutationFn: () => consoleApi.provision(id), onSuccess: refreshInstances })

  const handleReset = (gameboxId: number) => {
    if (!window.confirm('确定重置该实例吗？容器会被重建，端口可能变化。')) return
    reset.mutate(gameboxId)
  }
```

`state.gameboxes`/`state.checks` 是 WS 快照；HTTP 列表作为兜底。渲染：

```tsx
      <Card>
        <CardHeader className="gap-3 sm:flex-row sm:items-center sm:justify-between">
          <CardTitle>实例矩阵</CardTitle>
          {canAdmin ? (
            <div className="flex flex-wrap gap-2">
              <Button variant="outline" size="sm" disabled={reconcile.isPending} onClick={() => reconcile.mutate()}>
                {reconcile.isPending ? '对账中…' : '对账'}
              </Button>
              <Button variant="outline" size="sm" disabled={provision.isPending} onClick={() => provision.mutate()}>
                {provision.isPending ? '排队中…' : '拉起缺失实例'}
              </Button>
            </div>
          ) : null}
        </CardHeader>
        <CardContent>
          <InstanceMatrix
            boxes={(boxesQuery.data?.gameboxes ?? []).map((box) => {
              const live = state.gameboxes[box.id]
              return live ? { ...box, status: live.status } : box
            })}
            checks={state.checks}
            canReset={canOperate}
            pendingId={reset.isPending ? reset.variables ?? null : null}
            onReset={handleReset}
          />
          {mutationError(reset.error) ? <p className="mt-2 text-sm text-red-400">{mutationError(reset.error)}</p> : null}
          {mutationError(reconcile.error) ? <p className="mt-2 text-sm text-red-400">{mutationError(reconcile.error)}</p> : null}
          {mutationError(provision.error) ? <p className="mt-2 text-sm text-red-400">{mutationError(provision.error)}</p> : null}
        </CardContent>
      </Card>
```

页面顶部加：

```tsx
function mutationError(error: unknown): string | null {
  if (!error) return null
  return error instanceof Error ? error.message : '操作失败'
}
```

`EventLivePage.test.tsx` 的 console mock 在 Task 6 已包含 `gameboxes/reset/reconcile/provision`，`beforeEach` 也已返回空列表；确认没有缺失即可。再补一个页面级用例，验证重置后会重新拉取矩阵：

```tsx
  it('resets a gamebox and refetches the matrix', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    vi.mocked(consoleApi.gameboxes).mockResolvedValue({
      gameboxes: [{ id: 9, event_id: 7, team_id: 1, team_name: 'Blue', target_id: 10, target_name: 'shop', internal_port: 80, status: 'running', created_at: '', updated_at: '' }],
      counts: {},
    })
    vi.mocked(consoleApi.reset).mockResolvedValue({ gamebox_id: 9, host_port: 20001, port_changed: false })
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: '重置 Blue shop' }))
    await waitFor(() => expect(consoleApi.reset).toHaveBeenCalledWith(9))
    await waitFor(() => expect(vi.mocked(consoleApi.gameboxes).mock.calls.length).toBeGreaterThan(1))
  })

  it('shows reset to referees but keeps reconcile/provision admin-only', async () => {
    auth.role = 'referee'
    vi.mocked(consoleApi.gameboxes).mockResolvedValue({
      gameboxes: [{ id: 9, event_id: 7, team_id: 1, team_name: 'Blue', target_id: 10, target_name: 'shop', internal_port: 80, status: 'running', created_at: '', updated_at: '' }],
      counts: {},
    })
    renderPage()
    expect(await screen.findByRole('button', { name: '重置 Blue shop' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '对账' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '拉起缺失实例' })).not.toBeInTheDocument()
  })
```

（该文件需要补 `fireEvent` import。）

- [ ] **Step 5: 运行测试**

```bash
pnpm -C web test -- InstanceMatrix EventLivePage
```

Expected: PASS。

- [ ] **Step 6: 提交**

```bash
git add web/src/pages/admin
git commit -m "feat: add instance matrix and gamebox controls"
```

---

### Task 8: 回合操作与加减分

**Files:**
- Create: `web/src/pages/admin/RoundOpsPanel.tsx`
- Test: `web/src/pages/admin/RoundOpsPanel.test.tsx`
- Modify: `web/src/pages/admin/EventLivePage.tsx`
- Modify: `web/src/pages/admin/EventLivePage.test.tsx`

**Interfaces:**
- `RoundOpsPanel` props：
  - `eventStatus: EventStatus`
  - `rounds: RoundView[]`
  - `teams: Team[]`
  - `adjustments: AdjustmentView[]`
  - `canOperate: boolean`
  - `canFinish: boolean`
  - `pending: boolean`
  - `onTransition: (action: EventAction) => void`
  - `onRecompute: (seq: number) => void`
  - `onAdjust: (input: { team_id: number; points: number; reason: string }) => void`

- [ ] **Step 1: 写组件测试**

`web/src/pages/admin/RoundOpsPanel.test.tsx`：

```tsx
import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { RoundOpsPanel } from './RoundOpsPanel'

const rounds = [
  { id: 1, event_id: 7, seq: 1, status: 'settled', planned_start_at: '', started_at: '', ended_at: '', paused_at: null },
  { id: 2, event_id: 7, seq: 2, status: 'running', planned_start_at: '', started_at: '', ended_at: '', paused_at: null },
] as const
const teams = [
  { id: 1, event_id: 7, name: 'Blue', affiliation: '', invite_code: 'a', status: 'approved', member_count: 2, created_at: '', updated_at: '' },
] as const

describe('RoundOpsPanel', () => {
  it('pauses a running event', () => {
    const onTransition = vi.fn()
    render(
      <RoundOpsPanel
        eventStatus="running"
        rounds={[...rounds]}
        teams={[...teams]}
        adjustments={[]}
        canOperate
        canFinish
        pending={false}
        onTransition={onTransition}
        onRecompute={() => {}}
        onAdjust={() => {}}
      />,
    )
    fireEvent.click(screen.getByRole('button', { name: '暂停' }))
    expect(onTransition).toHaveBeenCalledWith('pause')
  })

  it('recomputes from the latest settled round when the event is not live', () => {
    const onRecompute = vi.fn()
    render(
      <RoundOpsPanel
        eventStatus="finished"
        rounds={[...rounds]}
        teams={[...teams]}
        adjustments={[]}
        canOperate
        canFinish
        pending={false}
        onTransition={() => {}}
        onRecompute={onRecompute}
        onAdjust={() => {}}
      />,
    )
    fireEvent.click(screen.getByRole('button', { name: /重算/ }))
    expect(onRecompute).toHaveBeenCalledWith(1)
  })

  it('submits an adjustment with the focused round', () => {
    const onAdjust = vi.fn()
    render(
      <RoundOpsPanel
        eventStatus="paused"
        rounds={[...rounds]}
        teams={[...teams]}
        adjustments={[]}
        canOperate
        canFinish
        pending={false}
        onTransition={() => {}}
        onRecompute={() => {}}
        onAdjust={onAdjust}
      />,
    )
    fireEvent.change(screen.getByLabelText('队伍'), { target: { value: '1' } })
    fireEvent.change(screen.getByLabelText('分值'), { target: { value: '-20' } })
    fireEvent.change(screen.getByLabelText('原因'), { target: { value: '迟到' } })
    fireEvent.click(screen.getByRole('button', { name: '记录加减分' }))
    expect(onAdjust).toHaveBeenCalledWith({ team_id: 1, points: -20, reason: '迟到' })
  })

  it('lets referees operate but not finish the event', () => {
    render(
      <RoundOpsPanel
        eventStatus="running"
        rounds={[...rounds]}
        teams={[...teams]}
        adjustments={[]}
        canOperate
        canFinish={false}
        pending={false}
        onTransition={() => {}}
        onRecompute={() => {}}
        onAdjust={() => {}}
      />,
    )
    expect(screen.getByRole('button', { name: '暂停' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '记录加减分' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '结束' })).not.toBeInTheDocument()
  })
})
```

- [ ] **Step 2: 运行测试确认失败**

```bash
pnpm -C web test -- RoundOpsPanel
```

Expected: FAIL（组件不存在）。

- [ ] **Step 3: 实现组件**

`web/src/pages/admin/RoundOpsPanel.tsx`：

```tsx
import { useMemo, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Select } from '@/components/ui/select'
import type { AdjustmentView, EventAction, EventStatus, RoundView, Team } from '@/lib/types'

export function RoundOpsPanel({
  eventStatus,
  rounds,
  teams,
  adjustments,
  canOperate,
  canFinish,
  pending,
  onTransition,
  onRecompute,
  onAdjust,
}: {
  eventStatus: EventStatus
  rounds: RoundView[]
  teams: Team[]
  adjustments: AdjustmentView[]
  canOperate: boolean
  canFinish: boolean
  pending: boolean
  onTransition: (action: EventAction) => void
  onRecompute: (seq: number) => void
  onAdjust: (input: { team_id: number; points: number; reason: string }) => void
}) {
  const [teamID, setTeamID] = useState('')
  const [points, setPoints] = useState('')
  const [reason, setReason] = useState('')

  const focused = useMemo(() => {
    const ordered = [...rounds].sort((a, b) => a.seq - b.seq)
    return ordered.filter((r) => r.status === 'running' || r.status === 'settling' || r.status === 'settled').at(-1)
  }, [rounds])
  const recomputeSeq = useMemo(() => {
    const settled = rounds.filter((r) => r.status === 'settled')
    return settled.length > 0 ? settled[0].seq : 0
  }, [rounds])
  const teamName = useMemo(() => new Map(teams.map((t) => [t.id, t.name])), [teams])

  const live = eventStatus === 'running' || eventStatus === 'paused'

  return (
    <Card>
      <CardHeader><CardTitle>回合与比分</CardTitle></CardHeader>
      <CardContent className="space-y-4">
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-sm text-slate-300">
            {focused ? `当前第 ${focused.seq} 回合 · ${focused.status}` : '暂无回合'}
          </span>
          {canOperate ? (
            <>
              {eventStatus === 'running' ? (
                <Button variant="outline" size="sm" disabled={pending} onClick={() => onTransition('pause')}>
                  暂停
                </Button>
              ) : null}
              {eventStatus === 'paused' ? (
                <Button variant="outline" size="sm" disabled={pending} onClick={() => onTransition('resume')}>
                  继续
                </Button>
              ) : null}
              {live && canFinish ? (
                <Button variant="destructive" size="sm" disabled={pending} onClick={() => onTransition('finish')}>
                  结束
                </Button>
              ) : null}
              {recomputeSeq > 0 && !live ? (
                <Button
                  variant="outline"
                  size="sm"
                  disabled={pending}
                  onClick={() => onRecompute(recomputeSeq)}
                >
                  重算第 {recomputeSeq} 回合起
                </Button>
              ) : null}
            </>
          ) : null}
        </div>

        {canOperate ? (
          <div className="space-y-3 rounded-lg border border-white/10 p-3">
            <div className="grid gap-2 sm:grid-cols-3">
              <div className="space-y-1">
                <Label htmlFor="adjust-team">队伍</Label>
                <Select id="adjust-team" value={teamID} onChange={(e) => setTeamID(e.target.value)}>
                  <option value="">选择队伍</option>
                  {teams.map((team) => (
                    <option key={team.id} value={team.id}>{team.name}</option>
                  ))}
                </Select>
              </div>
              <div className="space-y-1">
                <Label htmlFor="adjust-points">分值</Label>
                <Input id="adjust-points" type="number" value={points} onChange={(e) => setPoints(e.target.value)} />
              </div>
              <div className="space-y-1">
                <Label htmlFor="adjust-reason">原因</Label>
                <Input id="adjust-reason" value={reason} onChange={(e) => setReason(e.target.value)} />
              </div>
            </div>
            <Button
              size="sm"
              disabled={!teamID || !points || !reason.trim()}
              onClick={() => {
                onAdjust({ team_id: Number(teamID), points: Number(points), reason: reason.trim() })
                setTeamID('')
                setPoints('')
                setReason('')
              }}
            >
              记录加减分
            </Button>
          </div>
        ) : null}

        {adjustments.length > 0 ? (
          <div className="space-y-1">
            {adjustments.map((item) => (
              <div key={item.id} className="flex items-center justify-between text-sm">
                <span>{teamName.get(item.team_id) ?? `#${item.team_id}`} · {item.reason}</span>
                <span className="font-mono">{item.points > 0 ? `+${item.points}` : item.points}</span>
              </div>
            ))}
          </div>
        ) : (
          <p className="text-sm text-slate-500">当前回合没有加减分。</p>
        )}
      </CardContent>
    </Card>
  )
}
```

（`Select` 是 `components/ui/select.tsx` 的原生 select 包装；如果它不接受 `id` 透传，用 `aria-label` 也可以。）

- [ ] **Step 4: 接入页面**

`EventLivePage.tsx` 增加：

```tsx
import { RoundOpsPanel } from './RoundOpsPanel'
import { eventsApi } from '@/lib/events'
import { teamsApi } from '@/lib/teams'
import type { EventAction } from '@/lib/types'
```

查询与 mutation：

```tsx
  const roundsQuery = useQuery({
    queryKey: ['console-rounds', id], queryFn: () => consoleApi.rounds(id), enabled: id > 0, retry: false,
  })
  const teamsQuery = useQuery({
    queryKey: ['teams', id], queryFn: () => teamsApi.list(id), enabled: id > 0, retry: false,
  })
  const focusedRound = (() => {
    const rounds = roundsQuery.data?.rounds ?? []
    const ordered = [...rounds].sort((a, b) => a.seq - b.seq)
    return ordered.filter((r) => r.status === 'running' || r.status === 'settling' || r.status === 'settled').at(-1)
  })()
  const focusedSeq = focusedRound?.seq ?? 0
  const focusedRoundID = focusedRound?.id ?? 0
  const adjustmentsQuery = useQuery({
    queryKey: ['console-adjustments', id, focusedSeq],
    queryFn: () => consoleApi.adjustments(id, focusedSeq),
    enabled: id > 0 && focusedSeq > 0,
    retry: false,
  })

  const refreshRounds = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ['console-rounds', id] }),
      queryClient.invalidateQueries({ queryKey: ['console-adjustments', id] }),
      queryClient.invalidateQueries({ queryKey: ['console-overview', id] }),
    ])
  }
  const transition = useMutation({ mutationFn: (action: EventAction) => eventsApi.transition(id, action), onSuccess: refreshRounds })
  const recompute = useMutation({ mutationFn: (seq: number) => consoleApi.recompute(id, seq), onSuccess: refreshRounds })
  const adjust = useMutation({
    mutationFn: (input: { team_id: number; points: number; reason: string }) =>
      consoleApi.createAdjustment({
        event_id: id, team_id: input.team_id, round_id: focusedRoundID, points: input.points, reason: input.reason,
      }),
    onSuccess: refreshRounds,
  })
```

其中 `focusedRoundID` 与 `focusedSeq` 同源：从 `roundsQuery` 里取同一个 round 的 `id`。页面在 `overview.data` 就绪后再渲染面板：

```tsx
      <RoundOpsPanel
        eventStatus={data.event_status}
        rounds={roundsQuery.data?.rounds ?? []}
        teams={teamsQuery.data?.teams ?? []}
        adjustments={adjustmentsQuery.data?.adjustments ?? []}
        canOperate={canOperate}
        canFinish={canAdmin}
        pending={transition.isPending || recompute.isPending || adjust.isPending}
        onTransition={(action) => {
          if (action === 'finish' && !window.confirm('确定结束比赛吗？')) return
          transition.mutate(action)
        }}
        onRecompute={(seq) => {
          if (!window.confirm(`从第 ${seq} 回合起重算全部已结算回合？`)) return
          recompute.mutate(seq)
        }}
        onAdjust={(input) => {
          if (focusedRoundID === 0) return
          adjust.mutate(input)
        }}
      />
```

`transition.error` / `recompute.error` / `adjust.error` 用 `mutationError` 显示在面板下方。

`EventLivePage.test.tsx` 的 `beforeEach` 在 Task 6 已 mock `rounds`/`adjustments` 为空；确认存在即可。

- [ ] **Step 5: 运行测试**

```bash
pnpm -C web test -- RoundOpsPanel EventLivePage
```

Expected: PASS。

- [ ] **Step 6: 提交**

```bash
git add web/src/pages/admin
git commit -m "feat: add round controls and score adjustments"
```

---

### Task 9: 公告管理面板

**Files:**
- Create: `web/src/pages/admin/BulletinPanel.tsx`
- Test: `web/src/pages/admin/BulletinPanel.test.tsx`
- Modify: `web/src/pages/admin/EventLivePage.tsx`
- Modify: `web/src/pages/admin/EventLivePage.test.tsx`

**Interfaces:**
- `BulletinPanel` props：
  - `bulletins: AdminBulletin[]`
  - `canWrite: boolean`
  - `pending: boolean`
  - `onCreate: (input: { title: string; body: string; severity: AdminBulletin['severity']; published: boolean }) => void`
  - `onUpdate: (id: number, input: { title: string; body: string; severity: AdminBulletin['severity'] }) => void`
  - `onPublish: (id: number) => void`
  - `onDelete: (id: number) => void`

- [ ] **Step 1: 写组件测试**

`web/src/pages/admin/BulletinPanel.test.tsx`：

```tsx
import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { BulletinPanel } from './BulletinPanel'

const draft = {
  id: 1, event_id: 7, title: '维护通知', body: '十分钟后开始', severity: 'warning' as const,
  published_at: null, created_at: '', updated_at: '',
}

describe('BulletinPanel', () => {
  it('creates a published bulletin', () => {
    const onCreate = vi.fn()
    render(
      <BulletinPanel bulletins={[]} canWrite pending={false}
        onCreate={onCreate} onUpdate={() => {}} onPublish={() => {}} onDelete={() => {}} />,
    )
    fireEvent.change(screen.getByLabelText('标题'), { target: { value: '开赛' } })
    fireEvent.change(screen.getByLabelText('内容'), { target: { value: '五分钟后开始' } })
    fireEvent.change(screen.getByLabelText('级别'), { target: { value: 'critical' } })
    fireEvent.click(screen.getByLabelText('创建后立即发布'))
    fireEvent.click(screen.getByRole('button', { name: '新建公告' }))
    expect(onCreate).toHaveBeenCalledWith({
      title: '开赛', body: '五分钟后开始', severity: 'critical', published: true,
    })
  })

  it('publishes a draft', () => {
    const onPublish = vi.fn()
    render(
      <BulletinPanel bulletins={[draft]} canWrite pending={false}
        onCreate={() => {}} onUpdate={() => {}} onPublish={onPublish} onDelete={() => {}} />,
    )
    fireEvent.click(screen.getByRole('button', { name: '发布' }))
    expect(onPublish).toHaveBeenCalledWith(1)
  })

  it('hides write controls for referees', () => {
    render(
      <BulletinPanel bulletins={[draft]} canWrite={false} pending={false}
        onCreate={() => {}} onUpdate={() => {}} onPublish={() => {}} onDelete={() => {}} />,
    )
    expect(screen.queryByRole('button', { name: '新建公告' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '发布' })).not.toBeInTheDocument()
  })
})
```

- [ ] **Step 2: 运行测试确认失败**

```bash
pnpm -C web test -- BulletinPanel
```

Expected: FAIL（组件不存在）。

- [ ] **Step 3: 实现面板**

`web/src/pages/admin/BulletinPanel.tsx`：

```tsx
import { useState } from 'react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Select } from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import type { AdminBulletin } from '@/lib/types'

export function BulletinPanel({
  bulletins,
  canWrite,
  pending,
  onCreate,
  onUpdate,
  onPublish,
  onDelete,
}: {
  bulletins: AdminBulletin[]
  canWrite: boolean
  pending: boolean
  onCreate: (input: { title: string; body: string; severity: AdminBulletin['severity']; published: boolean }) => void
  onUpdate: (id: number, input: { title: string; body: string; severity: AdminBulletin['severity'] }) => void
  onPublish: (id: number) => void
  onDelete: (id: number) => void
}) {
  const [editing, setEditing] = useState<AdminBulletin | null>(null)
  const [title, setTitle] = useState('')
  const [body, setBody] = useState('')
  const [severity, setSeverity] = useState<AdminBulletin['severity']>('info')
  const [publishNow, setPublishNow] = useState(false)

  const reset = () => {
    setEditing(null)
    setTitle('')
    setBody('')
    setSeverity('info')
    setPublishNow(false)
  }

  const startEdit = (item: AdminBulletin) => {
    setEditing(item)
    setTitle(item.title)
    setBody(item.body)
    setSeverity(item.severity)
  }

  const submit = () => {
    if (!title.trim() || !body.trim()) return
    if (editing) {
      onUpdate(editing.id, { title: title.trim(), body: body.trim(), severity })
    } else {
      onCreate({ title: title.trim(), body: body.trim(), severity, published: publishNow })
    }
    reset()
  }

  return (
    <Card>
      <CardHeader><CardTitle>公告</CardTitle></CardHeader>
      <CardContent className="space-y-4">
        {canWrite ? (
          <div className="space-y-2 rounded-lg border border-white/10 p-3">
            <div className="space-y-1">
              <Label htmlFor="bulletin-title">标题</Label>
              <Input id="bulletin-title" value={title} onChange={(e) => setTitle(e.target.value)} />
            </div>
            <div className="space-y-1">
              <Label htmlFor="bulletin-body">内容</Label>
              <Textarea id="bulletin-body" value={body} onChange={(e) => setBody(e.target.value)} />
            </div>
            <div className="flex flex-wrap items-center gap-3">
              <div className="space-y-1">
                <Label htmlFor="bulletin-severity">级别</Label>
                <Select
                  id="bulletin-severity"
                  value={severity}
                  onChange={(e) => setSeverity(e.target.value as AdminBulletin['severity'])}
                >
                  <option value="info">info</option>
                  <option value="warning">warning</option>
                  <option value="critical">critical</option>
                </Select>
              </div>
              {!editing ? (
                <label className="flex items-center gap-2 text-sm text-slate-300">
                  <input type="checkbox" checked={publishNow} onChange={(e) => setPublishNow(e.target.checked)} />
                  创建后立即发布
                </label>
              ) : null}
            </div>
            <div className="flex gap-2">
              <Button size="sm" disabled={pending || !title.trim() || !body.trim()} onClick={submit}>
                {editing ? '保存公告' : '新建公告'}
              </Button>
              {editing ? <Button size="sm" variant="ghost" onClick={reset}>取消</Button> : null}
            </div>
          </div>
        ) : null}

        <div className="space-y-2">
          {bulletins.map((item) => (
            <div key={item.id} className="rounded-lg border border-white/10 p-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <span className="font-medium">{item.title}</span>
                  <Badge variant={item.published_at ? 'success' : 'muted'} className="ml-2">
                    {item.published_at ? '已发布' : '草稿'}
                  </Badge>
                </div>
                {canWrite ? (
                  <div className="flex gap-1">
                    {!item.published_at ? (
                      <Button size="xs" variant="outline" disabled={pending} onClick={() => onPublish(item.id)}>
                        发布
                      </Button>
                    ) : null}
                    <Button size="xs" variant="ghost" onClick={() => startEdit(item)}>编辑</Button>
                    <Button size="xs" variant="destructive" disabled={pending} onClick={() => onDelete(item.id)}>
                      删除
                    </Button>
                  </div>
                ) : null}
              </div>
              <p className="mt-1 text-sm text-slate-400">{item.body}</p>
            </div>
          ))}
          {bulletins.length === 0 ? <p className="text-sm text-slate-500">还没有公告。</p> : null}
        </div>
      </CardContent>
    </Card>
  )
}
```

- [ ] **Step 4: 接入页面**

`EventLivePage.tsx` 增加：

```tsx
import { BulletinPanel } from './BulletinPanel'
```

查询与 mutation：

```tsx
  const bulletinsQuery = useQuery({
    queryKey: ['console-bulletins', id],
    queryFn: () => consoleApi.bulletins(id),
    enabled: id > 0,
    retry: false,
  })
  const refreshBulletins = async () => {
    await queryClient.invalidateQueries({ queryKey: ['console-bulletins', id] })
  }
  const createBulletin = useMutation({
    mutationFn: (input: { title: string; body: string; severity: 'info' | 'warning' | 'critical'; published: boolean }) =>
      consoleApi.createBulletin(id, input),
    onSuccess: refreshBulletins,
  })
  const updateBulletin = useMutation({
    mutationFn: ({ id: bulletinId, ...input }: { id: number; title: string; body: string; severity: 'info' | 'warning' | 'critical' }) =>
      consoleApi.updateBulletin(id, bulletinId, input),
    onSuccess: refreshBulletins,
  })
  const publishBulletin = useMutation({
    mutationFn: (bulletinId: number) => consoleApi.publishBulletin(id, bulletinId),
    onSuccess: refreshBulletins,
  })
  const deleteBulletin = useMutation({
    mutationFn: (bulletinId: number) => consoleApi.deleteBulletin(id, bulletinId),
    onSuccess: refreshBulletins,
  })
```

渲染：

```tsx
      <BulletinPanel
        bulletins={bulletinsQuery.data?.bulletins ?? []}
        canWrite={canAdmin}
        pending={createBulletin.isPending || updateBulletin.isPending || publishBulletin.isPending || deleteBulletin.isPending}
        onCreate={(input) => createBulletin.mutate(input)}
        onUpdate={(bulletinId, input) => updateBulletin.mutate({ id: bulletinId, ...input })}
        onPublish={(bulletinId) => publishBulletin.mutate(bulletinId)}
        onDelete={(bulletinId) => {
          if (window.confirm('确定删除该公告吗？')) deleteBulletin.mutate(bulletinId)
        }}
      />
```

`EventLivePage.test.tsx` 的 `beforeEach` 在 Task 6 已 mock `bulletins` 为空；确认存在即可。

- [ ] **Step 5: 运行测试**

```bash
pnpm -C web test -- BulletinPanel EventLivePage
```

Expected: PASS。

- [ ] **Step 6: 提交**

```bash
git add web/src/pages/admin
git commit -m "feat: add bulletin management panel"
```

---

### Task 10: 文档与验收

**Files:**
- Modify: `README.md`
- Test: 全量回归（无新增文件）

**Interfaces:**
- Consumes: Task 1–9 的全部页面与 API。

- [ ] **Step 1: 更新 README**

把首行状态改为“开发中，当前为 M4：大屏、选手端与管理端实时运维台”，并在 M4 章节后追加：

```markdown
## M4 选手端与运维台（Plan 4B）

- 选手端：`/play`（我的靶机、自己的 Flag、提交/批量提交 Flag、自助重置、最近提交、公告）、`/play/team`（建队/入队/成员/改名）、`/play/scoreboard`（实时榜单）。
- 选手只读取“可参与赛事”：`registration`/`ready`/`running`/`paused` 中最新一场；报名期即可建队/入队。
- 批量提交 `POST /api/submissions/batch`（1–50 条，整批一个限流令牌）；自助重置 `POST /api/me/gameboxes/:id/reset`（仅在 `self_reset=cooldown` 时，60 秒冷却）。
- 运维台：`/admin/events/:id/live`，Staff 专用；referee 可暂停/恢复、重置、重算、加减分；admin/platform_admin 额外可对账、拉起、结束与公告。
- 实时数据走 `/api/ws`：选手订阅 `scoreboard,round,bulletins`；Staff 额外订阅 `gameboxes,submissions`。
- 新增只读端点：`GET /api/player/event`、`GET /api/player/team`、`GET /api/admin/events/:id/rounds/:seq/adjustments`；`GET /api/me/submissions` 改为类型化字段。
- 边界：审计查看与导出、备份、压测在 Plan 5；选手端不提供靶机重置（由裁判操作）。
```

同时改两处旧边界：
- `README.md:282` 句末“……M4 提供大屏页面与实时 API，选手端 UI 与管理端实时控制台归 Plan 4B”改为“……M4 提供大屏、实时 API、选手端与管理端实时运维台（Plan 4A/4B）”。
- M4 章节里的“选手端完整 UI 与管理端实时运维台在 Plan 4B”改为“反作弊、导出、压测与演练验收在 Plan 5”，删掉已完成的 4B 项。

- [ ] **Step 2: 全量验证**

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

Expected: 全部通过；lint 只允许既有 warning。

- [ ] **Step 3: 人工冒烟（开发环境）**

1. `docker compose -f deploy/docker-compose.dev.yml up -d` 起数据库，`go run ./cmd/server` 起后端，`pnpm -C web dev` 起前端。
2. `/setup` 建平台管理员 → 创建赛事 → 添加靶机 → 开放报名。
3. 用两个普通账号分别建队/入队；赛事 `ready` → `start`。
4. 选手 `/play` 看到自己的靶机与 Flag；提交对方 Flag，`/play/scoreboard` 出现实时分数；打开 `self_reset=cooldown` 后重置自己的实例；批量提交多行 Flag。
5. 管理员 `/admin/events/:id/live`：矩阵显示实例；重置一个实例后矩阵状态刷新；创建公告后选手榜单页出现公告；暂停/继续/结束按钮生效。
6. referee 账号打开运维台：可以暂停/恢复、重置、加减分、重算；看不到公告写与拉起/对账。

- [ ] **Step 4: 验收对照**

- [ ] 报名期建队/入队：`TestPlayerEventVisibleDuringRegistration`、`TestPlayerTeamCreateAndRead`、`PlayTeamPage` 测试。
- [ ] 选手提交与错误提示：`PlayPage` 的提交成功、429 与批量结果用例。
- [ ] 批量与自助重置：`TestPlayerBatchSubmit`、`TestPlayerSelfResetRespectsRuleAndCooldown`、`PlayPage` 的重置用例。
- [ ] 实时榜单：`PlayScoreboardPage` 快照用例、`realtime.test.ts`。
- [ ] 运维台权限：`EventLivePage` 的 referee 用例（重置可见、对账/拉起隐藏）、`BulletinPanel` 的 referee 只读用例；后端 `TestRoundAdjustmentsReadOnlyForReferee`。
- [ ] 操作后刷新：重置/重算/加减分 mutation 的 invalidate 断言（页面测试中通过 mock 调用次数验证）。
- [ ] 无 Flag 泄漏：`TestPlayerSubmissionsAreTyped`、`TestScreenTokenNoLeak`。

- [ ] **Step 5: 提交**

```bash
git add README.md
git commit -m "docs: document M4 player and console flows"
```

---

## 完成定义

- 选手可以在浏览器完成建队/入队、查看靶机与自己的 Flag、提交 Flag、查看实时榜单。
- Staff 可以在运维台查看总览与实例矩阵；referee 可重置、暂停/恢复、重算、加减分，admin/platform_admin 额外可对账/拉起/结束/公告。
- 所有新增端点有后端测试，所有页面有组件测试，全量 `go test -p 1 -race ./...` 与 `pnpm -C web test` 通过。
- README 标明 4B 边界：审计查看/导出、备份、压测属于 Plan 5。
