# Shrike M5 E2E 与压测 Implementation Plan (Plan 5C)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 补齐 M5 的端到端验收与压测：用 fake 运行时跑通“建赛→导入队伍→开赛→提交→榜单变化→结束导出”的 Playwright E2E；用 k6 覆盖 100 队提交与 WS 订阅的 API/连接延迟；给出 M6 演练手册。

**Architecture:** 服务端新增 `GAMEBOX_RUNTIME=fake`（使用 `gamebox.NewFake`，跳过 Docker Ping 与容器级预检），E2E 用独立数据库 + 启动脚本跑真实 HTTP/浏览器；Playwright 只依赖已构建的前端与 fake 后端。压测用 k6 脚本（setup 走管理 API 造数据）测 API 与 WS 连接/快照延迟，hub 广播延迟用 Go benchmark 固化；完整 100 队跑法与 M6 演练写入 `docs/`。

**Tech Stack:** Go 1.23、chi、pgx、PostgreSQL 16；React 19；`@playwright/test`；`k6`（Docker 镜像运行）；Bash。

**Spec:** `docs/superpowers/specs/2026-11-28-shrike-design.md`（§14.1 测试、§14.2 验收 5、§15 M5/M6）

## Plan Series

| 计划 | 内容 |
|---|---|
| 已完成 M0–M4 | 基座、赛事、编排、回合、实时与大屏、选手端与运维台 |
| 已完成 5A/5B | 审计/导出/备份/文档；反作弊与 WS 加固、验收 6/7 |
| **本计划 5C** | Playwright E2E、k6 压测（验收 5）、M6 演练手册 |
| 6 | 演练赛执行（验收 1–4）与交付 |

## Global Constraints

- Go 1.23+；PostgreSQL 16；`GAMEBOX_RUNTIME` 仅接受 `docker`（默认）与 `fake`；`fake` 模式必须跳过 Docker 客户端创建与 Ping，且预检不执行容器 smoke。
- E2E 使用独立数据库（默认 `shrike_e2e`），每次启动前重建；不触碰开发库 `shrike`。
- Playwright 单 worker、串行；超时 120s；失败保留 trace。
- k6 脚本通过管理 API 造数据，不直接写库；阈值：HTTP p95 < 200ms、WS 连接+快照 p95 < 500ms；100 队为 full 档，smoke 档默认 10 队。
- 反作弊、审计、导出等既有行为不得因 fake 模式改变；flag 仍按真实密钥加密。
- 数据库测试 `TEST_DATABASE_URL` 未设置时 `t.Skip`；`go test -p 1`；一个任务一个 Conventional Commit。

## Review Focus

1. **fake 不泄漏到生产**：默认仍是 Docker；只有显式 `GAMEBOX_RUNTIME=fake` 才跳过 Ping，日志明确标注。测试在 Task 1。
2. **E2E 不碰开发库**：启动脚本只重建 `shrike_e2e`；E2E 的 admin/队伍/提交都在该库。测试在 Task 1/3。
3. **E2E 真断言**：提交后榜单出现该队分数、导出产生文件；删掉这些断言测试必须失败。测试在 Task 3。
4. **压测可复现**：k6 setup 只对管理员引导幂等；一次运行需要全新的 `shrike_e2e`（重跑 `serve.sh`），旧库会因队伍已存在（空密码）直接失败退出——这是接受的契约。阈值失败即非零退出；smoke 结果与 full 跑法写入文档。测试在 Task 4/5。
5. **演练手册可执行**：M6 的 10 队×2 靶机×3 回合步骤、故障注入与验收 1–4 判定可照做。测试在 Task 6。

---

### Task 1: fake 运行时模式与 E2E 启动脚本

**Files:**
- Modify: `internal/config/config.go`
- Test: `internal/config/config_test.go`
- Modify: `cmd/server/main.go`
- Create: `web/e2e/serve.sh`（可执行）
- Modify: `.gitignore`

**Interfaces:**
- `Config.GameboxRuntime string`（`docker|fake`，默认 `docker`）
- `web/e2e/serve.sh`：重建 `shrike_e2e`、构建前端、以 fake 模式启动服务。

- [ ] **Step 1: 写配置测试**

`internal/config/config_test.go` 追加：

```go
func TestGameboxRuntimeValidation(t *testing.T) {
	t.Setenv("SECRET_KEY", strings.Repeat("a", 32))
	t.Setenv("DATABASE_URL", "postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable")
	t.Setenv("GAMEBOX_RUNTIME", "fake")
	cfg, err := Load()
	if err != nil || cfg.GameboxRuntime != "fake" {
		t.Fatalf("fake: cfg=%+v err=%v", cfg, err)
	}
	t.Setenv("GAMEBOX_RUNTIME", "bogus")
	if _, err := Load(); err == nil {
		t.Fatalf("bogus runtime should fail")
	}
	t.Setenv("GAMEBOX_RUNTIME", "")
	if cfg, err := Load(); err != nil || cfg.GameboxRuntime != "docker" {
		t.Fatalf("default: cfg=%+v err=%v", cfg, err)
	}
}
```

（imports 若无 `strings` 补上。）

- [ ] **Step 2: 运行确认失败**

```bash
go test ./internal/config -run TestGameboxRuntime -v
```

Expected: FAIL（`GameboxRuntime` 不存在）。

- [ ] **Step 3: 实现配置**

`internal/config/config.go`：

```go
	GameboxRuntime string
...
		GameboxRuntime:      env("GAMEBOX_RUNTIME", "docker"),
```

Load 校验（与其他字段校验同处）：

```go
	if c.GameboxRuntime != "docker" && c.GameboxRuntime != "fake" {
		return Config{}, fmt.Errorf("GAMEBOX_RUNTIME must be docker or fake")
	}
```

- [ ] **Step 4: main 接入 fake**

`cmd/server/main.go` 的 runtime 构造改为：

```go
	var runtime gamebox.Runtime
	var dockerRT *gamebox.DockerRuntime
	if cfg.GameboxRuntime == "fake" {
		logger.Warn("using fake gamebox runtime; no containers will be created")
		runtime = gamebox.NewFake()
	} else {
		dockerRT, err = gamebox.NewDockerRuntime()
		if err != nil {
			logger.Error("docker client failed", "error", err)
			os.Exit(1)
		}
		defer func() { _ = dockerRT.Close() }()
		pingCtx, cancelPing := context.WithTimeout(context.Background(), 5*time.Second)
		if err := dockerRT.Ping(pingCtx); err != nil {
			cancelPing()
			logger.Error("docker engine unavailable; mount /var/run/docker.sock and retry", "error", err)
			os.Exit(1)
		}
		cancelPing()
		runtime = dockerRT
	}
```

预检在 fake 模式下不挂容器 smoke：

```go
	probe := preflight.Probe(nil)
	if dockerRT != nil {
		probe = preflight.DockerProbe{...}
	}
	handler := httpapi.New(httpapi.Deps{..., Preflight: preflight.Runner{..., Probe: probe}})
```

（把原来的 `runtime` 变量改为上面的 `runtime`；`gamebox.ServiceConfig.Runtime` 用 `runtime`。）

- [ ] **Step 5: E2E 启动脚本**

`web/e2e/serve.sh`：

```bash
#!/usr/bin/env bash
# 启动 E2E 服务：重建独立数据库、构建前端、以 fake 运行时启动平台。
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/../.." && pwd)
ADMIN_DSN=${E2E_ADMIN_DSN:-postgres://shrike:shrike@localhost:55432/postgres?sslmode=disable}
E2E_DSN=${E2E_DATABASE_URL:-postgres://shrike:shrike@localhost:55432/shrike_e2e?sslmode=disable}

psql "$ADMIN_DSN" -v ON_ERROR_STOP=1 \
  -c 'DROP DATABASE IF EXISTS shrike_e2e' \
  -c 'CREATE DATABASE shrike_e2e'

cd "$ROOT"
pnpm -C web build

export APP_ENV=development
export HTTP_ADDR=127.0.0.1:18080
export DATABASE_URL="$E2E_DSN"
export SECRET_KEY=0123456789abcdef0123456789abcdef
export ADMIN_BOOTSTRAP_TOKEN=e2e-bootstrap-token
export GAMEBOX_RUNTIME=fake
export CHECKER_DIR="$ROOT/checkers"
export PUBLIC_HOST=127.0.0.1
export PORT_RANGE_START=19000
export PORT_RANGE_END=19100
export TRUST_PROXY=${TRUST_PROXY:-false}
exec go run ./cmd/server
```

```bash
chmod +x web/e2e/serve.sh
```

`.gitignore` 追加：

```gitignore
web/playwright-report/
web/test-results/
web/.playwright/
```

- [ ] **Step 6: 验证**

```bash
go test ./internal/config -run TestGameboxRuntime -v
go build ./...
bash -n web/e2e/serve.sh
```

Expected: PASS；脚本语法通过。

- [ ] **Step 7: 提交**

```bash
git add internal/config cmd/server/main.go web/e2e/serve.sh .gitignore
git commit -m "feat: add fake gamebox runtime for E2E"
```

---

### Task 2: Playwright 安装、配置与 API 助手

**Files:**
- Modify: `web/package.json` / `web/pnpm-lock.yaml`
- Create: `web/playwright.config.ts`
- Create: `web/e2e/api.ts`
- Create: `web/e2e/smoke.spec.ts`
- Modify: `Makefile`（`e2e` 目标）

**Interfaces:**
- `pnpm -C web test:e2e` 运行 Playwright；`make e2e` 等价。
- `e2e/api.ts`：`BASE`、`setupAdmin`、`login`、`api`、`createEvent`、`importTeams`、`transition` 等。

- [ ] **Step 1: 安装依赖**

```bash
pnpm -C web add -D @playwright/test
pnpm -C web exec playwright install chromium
```

若浏览器下载被网络阻断，记录为环境限制并继续（配置与测试仍提交；CI 需自行安装浏览器）。

- [ ] **Step 2: 配置**

`web/playwright.config.ts`：

```ts
import { defineConfig, devices } from '@playwright/test'

export default defineConfig({
  testDir: './e2e',
  timeout: 120_000,
  fullyParallel: false,
  workers: 1,
  retries: 0,
  reporter: [['list']],
  use: {
    baseURL: process.env.E2E_BASE_URL ?? 'http://127.0.0.1:18080',
    trace: 'retain-on-failure',
    ...devices['Desktop Chrome'],
  },
  webServer: {
    command: 'bash e2e/serve.sh',
    url: 'http://127.0.0.1:18080/healthz',
    reuseExistingServer: false,
    timeout: 180_000,
    stdout: 'pipe',
    stderr: 'pipe',
  },
})
```

`web/package.json` scripts 增加：

```json
    "test:e2e": "playwright test",
```

`Makefile` 增加：

```make
e2e:
	cd web && pnpm test:e2e
```

- [ ] **Step 3: API 助手**

`web/e2e/api.ts`：

```ts
import { APIRequestContext, expect } from '@playwright/test'

export const BASE = process.env.E2E_BASE_URL ?? 'http://127.0.0.1:18080'
const BOOTSTRAP_TOKEN = 'e2e-bootstrap-token'

export async function setupAdmin(request: APIRequestContext, username = 'root', password = 'e2e-password-123') {
  const res = await request.post(`${BASE}/api/setup`, {
    data: { token: BOOTSTRAP_TOKEN, username, password },
  })
  expect(res.status()).toBe(201)
}

export async function login(request: APIRequestContext, username: string, password: string) {
  const res = await request.post(`${BASE}/api/auth/login`, { data: { username, password } })
  expect(res.status()).toBe(200)
  const me = await request.get(`${BASE}/api/auth/me`)
  expect(me.status()).toBe(200)
  const body = (await me.json()) as { csrf_token: string }
  return { csrf: body.csrf_token }
}

type Method = 'GET' | 'POST' | 'PATCH' | 'DELETE'

export async function api(
  request: APIRequestContext,
  method: Method,
  path: string,
  csrf: string,
  data?: unknown,
) {
  const res = await request.fetch(`${BASE}/api${path}`, {
    method,
    headers: {
      'X-CSRF-Token': csrf,
      ...(data === undefined ? {} : { 'Content-Type': 'application/json' }),
    },
    data: data === undefined ? undefined : JSON.stringify(data),
  })
  return res
}

export async function createEvent(request: APIRequestContext, csrf: string) {
  const res = await api(request, 'POST', '/admin/events', csrf, {
    name: 'E2E CTF',
    registration_mode: 'open_approval',
    round_duration_seconds: 300,
    public_scoreboard: true,
  })
  expect(res.status()).toBe(201)
  return (await res.json()) as { id: number }
}

export async function createTarget(request: APIRequestContext, csrf: string, eventId: number) {
  const res = await api(request, 'POST', `/admin/events/${eventId}/targets`, csrf, {
    name: 'web',
    image: 'nginx:latest',
    internal_port: 80,
    flag_delivery: 'file',
    flag_file_path: '/flag',
    checker_type: 'builtin_http',
    checker_config: { url: 'http://127.0.0.1:1/', expected_status: [200], timeout_ms: 1000 },
    attack_points: 50,
  })
  expect(res.status()).toBe(201)
}

export async function importTeams(request: APIRequestContext, csrf: string, eventId: number) {
  const csv = [
    'team_name,affiliation,captain_username,member_usernames',
    'Blue,ACME,blue-captain,',
    'Red,ACME,red-captain,',
  ].join('\n')
  const res = await request.fetch(`${BASE}/api/admin/events/${eventId}/teams/import`, {
    method: 'POST',
    headers: { 'Content-Type': 'text/csv', 'X-CSRF-Token': csrf },
    data: csv,
  })
  expect(res.status()).toBe(201)
  const text = await res.text()
  const rows = text.trim().split('\n').slice(1).map((line) => line.split(','))
  const credentials = new Map<string, string>()
  for (const [username, password] of rows) {
    if (username && password) credentials.set(username, password)
  }
  return credentials
}

export async function transition(request: APIRequestContext, csrf: string, eventId: number, action: string) {
  const res = await api(request, 'POST', `/admin/events/${eventId}/transition`, csrf, { action })
  expect(res.status()).toBe(200)
}

export async function seedReadyEvent(request: APIRequestContext, csrf: string) {
  const event = await createEvent(request, csrf)
  await createTarget(request, csrf, event.id)
  const credentials = await importTeams(request, csrf, event.id)
  await transition(request, csrf, event.id, 'preflight')
  await transition(request, csrf, event.id, 'ready')
  return { eventID: event.id, credentials }
}
```

- [ ] **Step 4: 冒烟测试**

`web/e2e/smoke.spec.ts`：

```ts
import { expect, test } from '@playwright/test'

test('health endpoint responds', async ({ request }) => {
  const res = await request.get('http://127.0.0.1:18080/healthz')
  expect(res.status()).toBe(200)
  await expect(res.json()).resolves.toEqual({ status: 'ok' })
})

test('setup page is reachable', async ({ page }) => {
  await page.goto('/setup')
  await expect(page.getByRole('heading')).toBeVisible()
})
```

- [ ] **Step 5: 运行**

```bash
bash -n web/e2e/serve.sh
cd web && pnpm exec playwright test e2e/smoke.spec.ts
```

Expected: 2 passed（浏览器可用时）；若浏览器下载失败，记录环境限制。

- [ ] **Step 6: 提交**

```bash
git add web/package.json web/pnpm-lock.yaml web/playwright.config.ts web/e2e Makefile
git commit -m "test: add Playwright harness"
```

---

### Task 3: 全流程 E2E

**Files:**
- Create: `web/e2e/flow.spec.ts`
- Modify: `Makefile`（可选：`e2e` 依赖 `web/e2e/serve.sh`）

**Interfaces:**
- Consumes: Task 2 的 `e2e/api.ts`、fake 运行时、独立 E2E 库。

- [ ] **Step 1: 写测试**

`web/e2e/flow.spec.ts`：

```ts
import { expect, test } from '@playwright/test'
import { BASE, login, seedReadyEvent, setupAdmin, transition } from './api'

test('create, run, submit, score and export', async ({ page, browser, playwright }) => {
  const adminCtx = await playwright.request.newContext({ baseURL: BASE })
  await setupAdmin(adminCtx)
  const admin = await login(adminCtx, 'root', 'e2e-password-123')
  const { eventID, credentials } = await seedReadyEvent(adminCtx, admin.csrf)
  await transition(adminCtx, admin.csrf, eventID, 'start')

  const redCtx = await playwright.request.newContext({ baseURL: BASE })
  const redPassword = credentials.get('red-captain')
  expect(redPassword).toBeTruthy()
  await login(redCtx, 'red-captain', redPassword!)
  // 回合启动/Flag 轮换是异步 job：等 Red 的靶机就绪并能看到自己的 Flag。
  await expect
    .poll(async () => {
      const res = await redCtx.get(`${BASE}/api/me/gameboxes`)
      const body = (await res.json()) as { gameboxes: Array<{ flag?: string }> }
      return body.gameboxes.some((box) => Boolean(box.flag))
    }, { timeout: 30_000 })
    .toBe(true)
  const boxesRes = await redCtx.get(`${BASE}/api/me/gameboxes`)
  const boxes = (await boxesRes.json()) as { gameboxes: Array<{ flag?: string }> }
  const redFlag = boxes.gameboxes.find((box) => box.flag)?.flag
  expect(redFlag).toBeTruthy()

  // Blue 在真实页面登录并提交 Red 的 Flag。
  await page.goto('/login')
  await page.getByLabel('用户名').fill('blue-captain')
  await page.getByLabel('密码').fill(credentials.get('blue-captain')!)
  await page.getByRole('button', { name: '登录' }).click()
  await page.waitForURL('**/play')
  await expect(page.getByText('web', { exact: true }).first()).toBeVisible()
  await page.getByLabel('提交 Flag').fill(redFlag!)
  await page.getByRole('button', { name: '提交' }).click()
  await expect(page.getByText(/得分 \+50/)).toBeVisible({ timeout: 15_000 })

  // 实时榜单出现 Blue。
  await page.goto('/play/scoreboard')
  await expect(page.getByText('Blue')).toBeVisible({ timeout: 15_000 })

  // 管理端导出成绩。
  const adminContext = await browser.newContext()
  const adminPage = await adminContext.newPage()
  await adminPage.goto('/login')
  await adminPage.getByLabel('用户名').fill('root')
  await adminPage.getByLabel('密码').fill('e2e-password-123')
  await adminPage.getByRole('button', { name: '登录' }).click()
  await adminPage.waitForURL('**/admin')
  await adminPage.goto(`/admin/events/${eventID}`)
  const downloadPromise = adminPage.waitForEvent('download')
  await adminPage.getByRole('button', { name: '导出成绩' }).click()
  const download = await downloadPromise
  expect(download.suggestedFilename()).toBe(`scores-${eventID}.csv`)
  await adminContext.close()

  // 结束赛事。
  await transition(adminCtx, admin.csrf, eventID, 'finish')
  const eventRes = await adminCtx.get(`${BASE}/api/admin/events/${eventID}`)
  expect((await eventRes.json()).status).toBe('finished')
  await adminCtx.dispose()
  await redCtx.dispose()
})
```

- [ ] **Step 2: 运行**

```bash
cd web
pnpm exec playwright test e2e/flow.spec.ts
```

Expected: 1 passed（浏览器可用时）。若失败：
- 登录页/导航文案变化 → 更新选择器，不改断言目标；
- 队伍导入/预检在 fake 模式失败 → 修 fake 模式或脚本，不放宽断言。

- [ ] **Step 3: 提交**

```bash
git add web/e2e/flow.spec.ts Makefile
git commit -m "test: cover the full contest flow in Playwright"
```

---

### Task 4: k6 压测脚本

**Files:**
- Create: `deploy/loadtest/k6.js`
- Create: `deploy/loadtest/README.md`

**Interfaces:**
- `SCALE=smoke|full`：smoke=10 队，full=100 队；`BASE_URL` 默认 `http://127.0.0.1:18080`。
- 阈值：提交 API p95 < 200ms；WS 连接+首帧 p95 < 500ms。
- 场景：`submit`（每 VU 一队，6 秒一次）、`ws`（大屏 token 订阅 scoreboard）。
- 幂等性：setup 只幂等引导管理员；每次运行前用 `serve.sh` 重建 `shrike_e2e`，否则导入已存在队伍拿到空密码，setup 直接报错退出。

- [ ] **Step 1: 写脚本**

`deploy/loadtest/k6.js`：

```js
import http from 'k6/http'
import ws from 'k6/ws'
import { check, sleep } from 'k6'
import { Trend } from 'k6/metrics'

const BASE = __ENV.BASE_URL || 'http://127.0.0.1:18080'
const SCALE = __ENV.SCALE || 'smoke'
const TEAMS = SCALE === 'full' ? 100 : 10
const ADMIN_PASSWORD = 'loadtest-admin-123'
const snapshotMs = new Trend('ws_snapshot_ms', true)

export const options = {
  scenarios: {
    submit: { executor: 'constant-vus', exec: 'submit', vus: TEAMS, duration: '60s' },
    ws: { executor: 'constant-vus', exec: 'wsScenario', vus: 10, duration: '60s' },
  },
  thresholds: {
    'http_req_duration{scenario:submit}': ['p(95)<200'],
    ws_snapshot_ms: ['p(95)<500'],
  },
}

function post(path, body, headers = {}) {
  return http.post(`${BASE}${path}`, JSON.stringify(body), {
    headers: { 'Content-Type': 'application/json', ...headers },
  })
}

function login(username, password, ip) {
  const headers = { 'X-Forwarded-For': ip }
  const res = post('/api/auth/login', { username, password }, headers)
  if (res.status !== 200) throw new Error(`login ${username}: ${res.status} ${res.body}`)
  const me = http.get(`${BASE}/api/auth/me`, { headers })
  return me.json('csrf_token')
}

function authed(method, path, csrf, body) {
  const params = { headers: { 'X-CSRF-Token': csrf } }
  if (body !== undefined) {
    params.headers['Content-Type'] = 'application/json'
    return http.request(method, `${BASE}${path}`, JSON.stringify(body), params)
  }
  return http.request(method, `${BASE}${path}`, null, params)
}

function credentialsFromCSV(raw) {
  const map = {}
  const lines = raw.trim().split('\n').slice(1)
  for (const line of lines) {
    const [username, password] = line.split(',')
    if (username && password) map[username] = password
  }
  return map
}

export function setup() {
  const status = http.get(`${BASE}/api/setup/status`).json()
  if (status.needs_setup) {
    const setup = post('/api/setup', { token: 'e2e-bootstrap-token', username: 'root', password: ADMIN_PASSWORD })
    if (setup.status !== 201) throw new Error(`setup: ${setup.status}`)
  }
  const adminCSRF = login('root', ADMIN_PASSWORD, '127.0.0.1')
  const event = authed('POST', '/api/admin/events', adminCSRF, {
    name: `load-${SCALE}`,
    registration_mode: 'open_approval',
    round_duration_seconds: 1800,
    public_scoreboard: true,
  })
  if (event.status !== 201) throw new Error(`event: ${event.status} ${event.body}`)
  const eventID = event.json('id')
  const screenToken = event.json('screen_token')

  const target = authed('POST', `/api/admin/events/${eventID}/targets`, adminCSRF, {
    name: 'web',
    image: 'nginx:latest',
    internal_port: 80,
    flag_delivery: 'file',
    flag_file_path: '/flag',
    checker_type: 'builtin_http',
    checker_config: { url: 'http://127.0.0.1:1/', expected_status: [200], timeout_ms: 1000 },
    attack_points: 50,
  })
  if (target.status !== 201) throw new Error(`target: ${target.status} ${target.body}`)

  const lines = ['team_name,affiliation,captain_username,member_usernames']
  for (let i = 0; i < TEAMS; i++) lines.push(`Team ${i},loadtest,team${i},`)
  const imported = http.post(`${BASE}/api/admin/events/${eventID}/teams/import`, lines.join('\n'), {
    headers: { 'Content-Type': 'text/csv', 'X-CSRF-Token': adminCSRF },
  })
  if (imported.status !== 201) throw new Error(`import: ${imported.status} ${imported.body}`)
  const credentials = credentialsFromCSV(imported.body)

  for (const action of ['preflight', 'ready', 'start']) {
    const res = authed('POST', `/api/admin/events/${eventID}/transition`, adminCSRF, { action })
    if (res.status !== 200) throw new Error(`${action}: ${res.status} ${res.body}`)
  }
  sleep(10)

  const teams = []
  for (let i = 0; i < TEAMS; i++) {
    const username = `team${i}`
    teams.push({
      username,
      password: credentials[username],
      // Per-VU X-Forwarded-For keeps the login rate limiter from collapsing all
      // 100 logins onto one IP; the load-test server must run TRUST_PROXY=true.
      ip: `10.0.${Math.floor(i / 250)}.${(i % 250) + 1}`,
    })
  }
  return { eventID, screenToken, teams }
}

let cachedCSRF = ''
let cachedUser = ''

export function submit(data) {
  const team = data.teams[(__VU - 1) % data.teams.length]
  if (cachedUser !== team.username) {
    cachedCSRF = login(team.username, team.password, team.ip)
    cachedUser = team.username
  }
  const res = http.post(
    `${BASE}/api/submissions`,
    JSON.stringify({ flag: `flag{loadtest-${team.username}-${__ITER}}` }),
    {
      headers: {
        'Content-Type': 'application/json',
        'X-CSRF-Token': cachedCSRF,
        'X-Forwarded-For': team.ip,
      },
    },
  )
  check(res, { 'rejected as closed/not_found/limited': (r) => [400, 409, 429].includes(r.status) })
  sleep(6)
}

export function wsScenario(data) {
  const url = `${BASE.replace('http', 'ws')}/api/ws?event_id=${data.eventID}&topics=scoreboard&token=${data.screenToken}`
  const started = Date.now()
  const res = ws.connect(url, {}, (socket) => {
    socket.on('message', () => {
      snapshotMs.add(Date.now() - started)
      socket.close()
    })
    socket.setTimeout(() => socket.close(), 5000)
  })
  check(res, { 'ws connected': (r) => r && r.status === 101 })
  sleep(1)
}
```

脚本在 VU 级别缓存 csrf；每队使用独立的 `X-Forwarded-For`，因此压测服务必须 `TRUST_PROXY=true`（否则 100 次登录会撞登录 IP 限流）。提交场景保留 6 秒间隔以符合 10 次/分钟限流。

- [ ] **Step 2: 写运行说明**

`deploy/loadtest/README.md`：

```markdown
# k6 压测

前置：`TRUST_PROXY=true bash web/e2e/serve.sh`（fake 运行时、独立 `shrike_e2e` 库）；或使用独立测试主机。不要对生产库跑 full 档。

```bash
# smoke（10 队）
docker run --rm -i --network host \
  -e BASE_URL=http://127.0.0.1:18080 -e SCALE=smoke \
  grafana/k6 run - < deploy/loadtest/k6.js

# full（100 队，16 核 32GB 参考机）
docker run --rm -i --network host \
  -e BASE_URL=http://127.0.0.1:18080 -e SCALE=full \
  grafana/k6 run - < deploy/loadtest/k6.js
```

阈值失败时 k6 退出码非零。提交场景使用“格式正确但不存在的 Flag”，覆盖鉴权/限流/哈希查找路径；有效 Flag 的计分与广播由 E2E 与单元测试覆盖。
```

- [ ] **Step 3: 语法检查**

```bash
docker run --rm -i grafana/k6 inspect - < deploy/loadtest/k6.js
```

Expected: 输出场景与阈值；若 Docker/k6 镜像不可用，记录环境限制。

- [ ] **Step 4: 提交**

```bash
git add deploy/loadtest
git commit -m "test: add k6 load test scenarios"
```

---

### Task 5: 压测运行文档、广播基准与 smoke 记录

**Files:**
- Create: `internal/realtime/bench_test.go`
- Create: `docs/loadtest.md`
- Modify: `deploy/loadtest/README.md`（链接与结果表）

**Interfaces:**
- `BenchmarkHubPublishFanout`：100 个订阅者、单次 `Publish` 的分发耗时。
- `docs/loadtest.md`：环境、命令、阈值、结果模板与已知限制。

- [ ] **Step 1: 写 hub 基准**

`internal/realtime/bench_test.go`：

```go
package realtime

import (
	"context"
	"testing"
)

func BenchmarkHubPublishFanout(b *testing.B) {
	h := New(64, 128)
	subs := make([]*Subscriber, 0, 100)
	for i := 0; i < 100; i++ {
		sub, _, _, err := h.Subscribe(context.Background(), 1, []string{"scoreboard"}, 0)
		if err != nil {
			b.Fatalf("Subscribe: %v", err)
		}
		subs = append(subs, sub)
	}
	defer func() {
		for _, sub := range subs {
			sub.Close()
		}
	}()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.Publish(1, "scoreboard", i)
		for _, sub := range subs {
			<-sub.Events()
		}
	}
}
```

- [ ] **Step 2: 运行基准**

```bash
go test ./internal/realtime -run '^$' -bench BenchmarkHubPublishFanout -benchtime=2s
```

Expected: 输出 ns/op；把结果写入 `docs/loadtest.md` 的基线表。

- [ ] **Step 3: 写压测文档**

`docs/loadtest.md`：

```markdown
# 压测与验收 5

## 环境

- 参考机：16 核 32GB，PostgreSQL 同机。
- 服务：`TRUST_PROXY=true bash web/e2e/serve.sh`（fake 运行时、独立 `shrike_e2e` 库），或独立测试主机上的等价配置。
- 不要对生产库/生产服务跑 full 档。

## 档位

| 档位 | 队伍 | 场景 |
|---|---|---|
| smoke | 10 | 提交 + 10 路 WS，1 分钟 |
| full | 100 | 提交 + 10 路 WS，1 分钟 |

## 命令

```bash
docker run --rm -i --network host \
  -e BASE_URL=http://127.0.0.1:18080 -e SCALE=smoke \
  grafana/k6 run - < deploy/loadtest/k6.js
```

## 阈值

- `http_req_duration{scenario:submit}` p95 < 200ms。
- `ws_snapshot_ms` p95 < 500ms（连接 + 首帧）。

## 已知限制

- 提交场景使用“格式正确但不存在”的 Flag，验证鉴权、限流、哈希查找与拒绝路径；有效 Flag 的计分与广播由 E2E、单测和 hub 基准覆盖。
- `ws_snapshot_ms` 是连接+快照延迟，不等于广播端到端延迟；广播分发基线见下表。

## 基线（本机开发环境）

| 项目 | 结果 | 日期 |
|---|---|---|
| `BenchmarkHubPublishFanout`（100 订阅者） | 待填 | 待填 |
| smoke 提交 p95 | 待填 | 待填 |
| smoke WS 快照 p95 | 待填 | 待填 |

## full 档记录（16 核 32GB）

| 项目 | 结果 | 日期 |
|---|---|---|
| 提交 p95 | 待填 | 待填 |
| WS 快照 p95 | 待填 | 待填 |
| 错误率 | 待填 | 待填 |

## 验收 5 判定

- 提交 p95 < 200ms 且 WS 快照 p95 < 500ms → 通过。
- 任一阈值失败：记录瓶颈（DB 连接、CPU、限流），修复后重跑；不得放宽阈值。
```

- [ ] **Step 4: 跑 smoke 并填表**

```bash
TRUST_PROXY=true bash web/e2e/serve.sh &
SERVER_PID=$!
# 等 /healthz 就绪后
docker run --rm -i --network host \
  -e BASE_URL=http://127.0.0.1:18080 -e SCALE=smoke \
  grafana/k6 run - < deploy/loadtest/k6.js
kill $SERVER_PID
```

把 k6 输出的 p95 与基准 ns/op 填入 `docs/loadtest.md`。若 Docker/k6 拉取失败，保留“待填”并记录环境限制。

- [ ] **Step 5: 提交**

```bash
git add internal/realtime/bench_test.go docs/loadtest.md deploy/loadtest/README.md
git commit -m "test: record load test baselines and runbook"
```

---

### Task 6: M6 演练手册

**Files:**
- Create: `docs/rehearsal.md`
- Modify: `README.md`（链接）

**Interfaces:**
- 10 队 × 2 靶机 × 3 回合的真实 Docker 演练步骤，验收 1–4 判定与记录表。

- [ ] **Step 1: 写手册**

`docs/rehearsal.md`：

```markdown
# 演练赛手册（M6）

目标：用 10 队 × 2 靶机 × 3 回合验证验收标准 1–4。使用 `deploy/docker-compose.yml` 与真实 Docker，fake 运行时只用于 E2E/压测。

## 准备

1. 专用主机，Docker 24+，16GB 内存，`/var/run/docker.sock` 可用。
2. 准备 10 支队伍的 CSV（`team_name,affiliation,captain_username,member_usernames`）与两个靶机镜像（轻量、能读取 `/flag`）。
3. `cp deploy/.env.example deploy/.env`，设置 `PUBLIC_BASE_URL`、`PUBLIC_HOST`、`SECRET_KEY`、`POSTGRES_PASSWORD`、`ADMIN_BOOTSTRAP_TOKEN`。
4. `docker compose -f deploy/docker-compose.yml up -d`，`docker compose exec platform /platform doctor` 全绿。

## 验收 1：10 分钟可开赛

```bash
date +%T
# 打开 /setup 建管理员；创建赛事；添加 2 个靶机；导入 10 队；
# 预检 → 进入待开赛 → 开始比赛
date +%T
```

判定：从 `up -d` 到比赛开始 ≤ 10 分钟；靶机全部 `running`。

## 验收 2：3 回合分数正确

- 每回合记录：Blue/Red 的防守分、各队攻击分、调整分、累计分。
- 结算后导出成绩 CSV（赛事详情「导出成绩」），与手工表逐行核对。
- 判定：10 队 × 2 靶机 × 3 回合全部一致；无重复计分。

## 验收 3：手动 kill 一个靶机

```bash
docker ps --filter label=shrike --format '{{.ID}} {{.Names}}'
docker kill <蓝队-web 容器ID>
```

- 等待下一回合结算；蓝队该靶机防守分为 0（若 `down_penalty>0` 再扣分）。
- 容器**不自动复活**；裁判在运维台「实例矩阵」对该格重置后恢复 `running`。
- 判定：分数与容器状态都符合上述行为。

## 验收 4：回合中重启平台

```bash
docker compose -f deploy/docker-compose.yml restart platform
```

- 回合只结算一次；重算/快照无重复加分。
- 容器状态与 DB 一致（运维台矩阵与 `docker ps` 对照）。
- 判定：分数、回合状态、容器状态三者在重启前后一致。

## 记录表

| 项 | 结果 | 备注 |
|---|---|---|
| 验收 1：开赛耗时 | 待填 | |
| 验收 2：分数核对 | 待填 | |
| 验收 3：kill 后防守分/恢复 | 待填 | |
| 验收 4：重启后一致性 | 待填 | |

## 失败处理

- 分数不一致：先看 `score_snapshots` 与审计 `round.settled`/`round.recomputed`，再按 `docs/audit-replay.md` 复盘。
- 容器不恢复：运维台「对账」→「重置」；仍失败按 `docs/deploy.md` 检查 Docker 与端口池。
- 数据恢复：见 `docs/backup-restore.md`，演练前先做一次备份。
```

- [ ] **Step 2: README 链接**

在 M5 章节末尾加：

```markdown
演练赛（M6）步骤与验收 1–4：见 [docs/rehearsal.md](docs/rehearsal.md)。
```

- [ ] **Step 3: 校验**

```bash
grep -n "docs/rehearsal.md" README.md
```

- [ ] **Step 4: 提交**

```bash
git add docs/rehearsal.md README.md
git commit -m "docs: add M6 rehearsal runbook"
```

---

### Task 7: 文档收尾与全量验证

**Files:**
- Modify: `README.md`
- Test: 全量回归

- [ ] **Step 1: README M5C 章节**

在 M5 安全章节后追加：

```markdown
### M5 E2E 与压测（Plan 5C）

- Playwright E2E：`pnpm -C web test:e2e`（fake 运行时 + 独立 `shrike_e2e` 库），覆盖建赛→导入队伍→开赛→提交→榜单→结束导出。
- k6 压测：`deploy/loadtest/k6.js`，`SCALE=smoke|full`；阈值与基线见 [docs/loadtest.md](docs/loadtest.md)。
- 验收 5：提交 p95 < 200ms、WS 快照 p95 < 500ms；广播分发用 `BenchmarkHubPublishFanout` 记录。
- 验收 6/7 已在 Plan 5B 完成；M6 演练见 [docs/rehearsal.md](docs/rehearsal.md)。
```

- [ ] **Step 2: 全量验证**

```bash
go build ./...
go vet ./...
golangci-lint run
gofmt -l internal cmd
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 -race ./...
go test ./internal/realtime -run '^$' -bench BenchmarkHubPublishFanout -benchtime=2s
pnpm -C web test
pnpm -C web build
pnpm -C web lint
bash -n web/e2e/serve.sh
```

E2E/压测按环境执行：

```bash
cd web && pnpm exec playwright test
docker run --rm -i --network host -e BASE_URL=http://127.0.0.1:18080 -e SCALE=smoke \
  grafana/k6 run - < deploy/loadtest/k6.js
```

无法安装浏览器或拉取 k6 镜像时，记录环境限制，不伪造结果。

- [ ] **Step 3: 验收对照**

- [ ] fake 模式：`TestGameboxRuntimeValidation`；默认仍 Docker。
- [ ] E2E：`web/e2e/flow.spec.ts` 通过（或记录环境限制）。
- [ ] 压测：smoke 结果填入 `docs/loadtest.md`；阈值失败不得放宽。
- [ ] M6：`docs/rehearsal.md` 链接可达。

- [ ] **Step 4: 提交**

```bash
git add README.md
git commit -m "docs: record M5 E2E and load test delivery"
```

---

## 完成定义

- `GAMEBOX_RUNTIME=fake` 可用且默认仍是 Docker；E2E 使用独立数据库。
- Playwright 全流程测试存在并可运行；下载断言覆盖导出。
- k6 脚本与阈值存在，smoke/full 跑法、结果表与限制写入文档；hub 广播有基准。
- M6 演练手册覆盖验收 1–4 与失败处理。
- 全量 Go/前端测试与 lint 通过；E2E/k6 的环境限制如实记录。
