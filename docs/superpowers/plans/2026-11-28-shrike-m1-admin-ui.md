# Shrike M1 Admin UI Implementation Plan (Plan 2B)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 为 M1 后端提供可用的管理端 UI：赛事列表/创建、赛事设置与生命周期、预检报告、靶机管理、队伍审批与 CSV 导入、赛事 staff 管理。

**Architecture:** 在现有 React SPA（`web/`）内新增管理端路由与页面，复用 `api` 客户端、`useMe`、TanStack Query、Tailwind/shadcn 兼容组件。所有数据来自 M1 后端 REST 接口；不新增后端行为。表单使用 React Hook Form + Zod；CSV 下载使用 Blob。

**Tech Stack:** React 19、TypeScript strict、Vite、Tailwind CSS 4、TanStack Router/Query、React Hook Form + Zod、Vitest。

**Spec:** `docs/superpowers/specs/2026-11-28-shrike-design.md`

## Plan Series

| 计划 | 内容 |
|---|---|
| 已完成 M0 | 认证、会话、RBAC 基座、部署、CI |
| 已完成 2A | M1 后端：赛事/队伍/靶机/预检/事件 RBAC |
| **本计划 2B** | M1 管理端 UI |
| 2C | M2 Docker 编排、Checker 执行、端口池、对账、重置 |
| 3 | M3 回合/计分/提交/排行榜 |
| 4 | M4–M6 实时、大屏、安全、压测、验收 |

## Global Constraints

- 后端 API 前缀 `/api`；会话 Cookie + `X-CSRF-Token`（现有 `api` 客户端已处理）。
- 所有管理接口要求平台管理员或赛事 staff；UI 必须处理 401/403/404/409/400，显示中文错误。
- 事件状态：`draft, preflight, registration, ready, running, paused, finished, archived`；只有 `draft` 可编辑设置/靶机。
- CSV 导入格式：`team_name,affiliation,captain_username,member_usernames`；成功返回 `text/csv` 附件；失败返回 JSON 错误。
- 靶机 `flag_delivery=checker` 只能配 `checker_type=script`；`flag_delivery=file` 需要绝对路径；脚本路径相对 `CHECKER_DIR`。
- 前端 UI 文案中文；标识符英文；深色主题，沿用 M0 的视觉基调。
- `pnpm -C web test`、`pnpm -C web build`、`tsc -b` 必须通过；一个任务一个 Conventional Commit。

## Review Focus

1. **API 合同一致性**：`rules`、`checker_config` 是 JSON 对象而非字符串；`start_at/end_at` 可空；`defense_points` 可空。与后端 `eventResponse/targetResponse/teamResponse` 完全对齐。测试在 Task 1。
2. **错误与权限**：非管理员看到 403；事件不存在 404；非 draft 编辑 409；表单显示后端 `fields` 错误而不是静默失败。测试在 Task 2/4。
3. **CSV 下载与错误分流**：成功响应是 CSV 而不是 JSON，失败响应是 JSON；客户端必须用 `text()`/`blob()` 并正确解析错误。测试在 Task 5。
4. **生命周期动作可见性**：只显示当前状态允许的动作；`preflight` 失败显示逐项报告且不改状态。测试在 Task 3。
5. **JSON 表单输入**：`env` 与 `checker_config` 的非法 JSON 必须在提交前被拦截，不能存成字符串。测试在 Task 4。
6. **数据刷新**：创建/审批/导入/状态变更后相关 query 失效并重新拉取；不依赖手刷页面。测试在 Task 2/5。

---

### Task 1: API 类型层、共享组件与路由骨架

**Files:**
- Create: `web/src/lib/types.ts`
- Create: `web/src/lib/events.ts`
- Create: `web/src/lib/teams.ts`
- Create: `web/src/lib/targets.ts`
- Create: `web/src/lib/staff.ts`
- Modify: `web/src/lib/api.ts`
- Create: `web/src/components/ui/badge.tsx`
- Create: `web/src/components/ui/table.tsx`
- Create: `web/src/components/ui/select.tsx`
- Create: `web/src/components/ui/textarea.tsx`
- Modify: `web/src/components/AppShell.tsx`
- Modify: `web/src/router.tsx`
- Test: `web/src/lib/api.test.ts`

**Interfaces:**
- Produces: `Event`, `EventRules`, `Target`, `Team`, `TeamMember`, `StaffMember`, `PreflightCheck`；`eventsApi.list/create/get/update/remove/preflight/transition`；`targetsApi.list/create/update/remove`；`teamsApi.list/updateStatus/importCsv`；`staffApi.list/add/remove`；`apiText`/`downloadBlob` helpers.

- [ ] **Step 1: 写 API 类型与错误解析测试**

在 `web/src/lib/api.test.ts` 追加：

```ts
it('parses the error envelope', async () => {
  const fetchMock = vi.fn().mockResolvedValue(
    new Response(JSON.stringify({ error: { code: 'event_not_editable', message: '赛事当前状态不允许修改' } }), {
      status: 409,
      headers: { 'Content-Type': 'application/json' },
    }),
  )
  vi.stubGlobal('fetch', fetchMock)
  await expect(api('/admin/events/1')).rejects.toMatchObject({
    status: 409,
    code: 'event_not_editable',
  })
})

it('returns text for CSV responses', async () => {
  const fetchMock = vi.fn().mockResolvedValue(
    new Response('username,password,team\nalice,pw,Blue\n', {
      status: 201,
      headers: { 'Content-Type': 'text/csv' },
    }),
  )
  vi.stubGlobal('fetch', fetchMock)
  await expect(apiText('/admin/events/1/teams/import', { method: 'POST', body: 'x' })).resolves.toContain('alice')
})
```

- [ ] **Step 2: 运行确认失败**

Run: `pnpm -C web test`
Expected: FAIL，`apiText` 未定义。

- [ ] **Step 3: 实现类型与 API 模块**

`web/src/lib/types.ts`：

```ts
export type EventStatus =
  | 'draft' | 'preflight' | 'registration' | 'ready'
  | 'running' | 'paused' | 'finished' | 'archived'

export type EventRules = {
  attack_points: number
  defense_points: number
  down_penalty: number
  attack_mode: 'fixed' | 'split'
  checker_retries: number
  checker_grace_seconds: number
  show_own_flag: boolean
  self_reset: 'off' | 'cooldown'
  max_team_size: number
  teardown_delay_seconds: number
}

export type Event = {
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
  public_scoreboard: boolean
  screen_token: string
  created_by: number | null
  created_at: string
  updated_at: string
}

export type Target = {
  id: number
  event_id: number
  name: string
  description: string
  image: string
  internal_port: number
  env: Record<string, string>
  flag_delivery: 'file' | 'checker' | 'none'
  flag_file_path: string
  checker_type: 'script' | 'builtin_http'
  checker_path: string
  checker_config: Record<string, unknown>
  cpu_limit: number
  memory_mb: number
  pids_limit: number
  attack_points: number
  defense_points: number | null
  enabled: boolean
  order_index: number
  created_at: string
  updated_at: string
}

export type Team = {
  id: number
  event_id: number
  name: string
  affiliation: string
  invite_code: string
  status: 'pending' | 'approved' | 'rejected'
  member_count: number
  created_at: string
  updated_at: string
}

export type TeamMember = { user_id: number; username: string; role: 'captain' | 'member' }
export type StaffMember = { user_id: number; username: string; role: 'admin' | 'referee' }

export type PreflightCheck = { name: string; ok: boolean; message: string; warning?: boolean }
export type PreflightReport = { ok: boolean; checks: PreflightCheck[] }
export type FieldError = { field: string; message: string }
```

`web/src/lib/events.ts`：

```ts
import { api, apiText } from './api'
import type { Event, PreflightReport } from './types'

export const eventsApi = {
  list: () => api<{ events: Event[] }>('/admin/events'),
  get: (id: number) => api<Event>(`/admin/events/${id}`),
  create: (body: unknown) => api<Event>('/admin/events', { method: 'POST', body: JSON.stringify(body) }),
  update: (id: number, body: unknown) => api<Event>(`/admin/events/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  remove: (id: number) => api<{ id: number }>(`/admin/events/${id}`, { method: 'DELETE' }),
  preflight: (id: number) => api<PreflightReport>(`/admin/events/${id}/preflight`, { method: 'POST' }),
  transition: (id: number, action: string) =>
    api<Event>(`/admin/events/${id}/transition`, { method: 'POST', body: JSON.stringify({ action }) }),
}
```

`web/src/lib/targets.ts`：

```ts
import { api } from './api'
import type { Target } from './types'

export const targetsApi = {
  list: (eventId: number) => api<{ targets: Target[] }>(`/admin/events/${eventId}/targets`),
  create: (eventId: number, body: unknown) =>
    api<Target>(`/admin/events/${eventId}/targets`, { method: 'POST', body: JSON.stringify(body) }),
  update: (eventId: number, id: number, body: unknown) =>
    api<Target>(`/admin/events/${eventId}/targets/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  remove: (eventId: number, id: number) =>
    api<{ id: number }>(`/admin/events/${eventId}/targets/${id}`, { method: 'DELETE' }),
}
```

`web/src/lib/teams.ts`：

```ts
import { api, apiText } from './api'
import type { Team } from './types'

export const teamsApi = {
  list: (eventId: number) => api<{ teams: Team[] }>(`/admin/events/${eventId}/teams`),
  updateStatus: (eventId: number, teamId: number, status: 'approved' | 'rejected') =>
    api<Team>(`/admin/events/${eventId}/teams/${teamId}`, {
      method: 'PATCH', body: JSON.stringify({ status }),
    }),
  importCsv: (eventId: number, csv: string) =>
    apiText(`/admin/events/${eventId}/teams/import`, {
      method: 'POST',
      headers: { 'Content-Type': 'text/csv' },
      body: csv,
    }),
}
```

`web/src/lib/staff.ts`：

```ts
import { api } from './api'
import type { StaffMember } from './types'

export const staffApi = {
  list: (eventId: number) => api<{ staff: StaffMember[] }>(`/admin/events/${eventId}/staff`),
  add: (eventId: number, username: string, role: 'admin' | 'referee') =>
    api<StaffMember>(`/admin/events/${eventId}/staff`, {
      method: 'POST', body: JSON.stringify({ username, role }),
    }),
  remove: (eventId: number, userId: number) =>
    api<{ status: string }>(`/admin/events/${eventId}/staff/${userId}`, { method: 'DELETE' }),
}
```

`apiText` 加入 `web/src/lib/api.ts`：

```ts
export async function apiText(path: string, init: RequestInit = {}): Promise<string> {
  const res = await request(path, init)
  return res.text()
}
```

把现有 `api` 的 fetch/错误处理抽成内部 `request`，`api` 与 `apiText` 共用；`downloadBlob` 可后续在页面内实现。

- [ ] **Step 4: 实现共享组件与导航**

`badge.tsx`：接受 `variant?: 'default'|'success'|'warning'|'danger'|'muted'`，Tailwind 类映射。
`table.tsx`：`Table/TableHeader/TableBody/TableRow/TableHead/TableCell` 薄封装。
`select.tsx`：原生 `<select>`，样式与 Input 一致。
`textarea.tsx`：原生 `<textarea>`，样式一致。
`AppShell.tsx`：导航增加 `Events`（`/admin/events`）与 `Dashboard`（`/admin`）。
`router.tsx`：新增 `/admin/events`、`/admin/events/$eventId` 路由（Task 2/3 填充页面）。

- [ ] **Step 5: 运行测试、类型检查并提交**

Run:

```bash
pnpm -C web test
pnpm -C web exec tsc -b
pnpm -C web build
```

Expected: PASS。

```bash
git add web/src/lib web/src/components web/src/router.tsx web/src/components/AppShell.tsx
git commit -m "feat: add admin API layer and shared UI primitives"
```

---

### Task 2: 赛事列表与创建

**Files:**
- Create: `web/src/pages/admin/EventsPage.tsx`
- Create: `web/src/pages/admin/EventForm.tsx`
- Test: `web/src/pages/admin/EventForm.test.tsx`
- Modify: `web/src/router.tsx`

**Interfaces:**
- Consumes: `eventsApi.list/create`、`ApiError`、`Button/Input/Card/Label/Select/Textarea`。
- Produces: `EventsPage`、`EventForm`（创建/编辑共用）。

- [ ] **Step 1: 写表单校验测试**

`EventForm.test.tsx`：渲染创建表单，空名称提交显示“赛事名称不能为空”；合法数据提交调用 `onSubmit` 一次。使用 `@testing-library/react` + `vi.fn()`。

- [ ] **Step 2: 运行确认失败**

Run: `pnpm -C web test`
Expected: FAIL。

- [ ] **Step 3: 实现 EventForm**

Zod schema：

```ts
const schema = z.object({
  name: z.string().trim().min(1, '赛事名称不能为空').max(64),
  description: z.string().max(2000).default(''),
  registration_mode: z.enum(['closed', 'invite', 'open_approval']),
  start_at: z.string().optional(),
  end_at: z.string().optional(),
  round_duration_seconds: z.coerce.number().min(60).max(1800),
  flag_format: z.string().min(1).max(32),
  public_scoreboard: z.boolean(),
  attack_points: z.coerce.number().min(0).max(1000),
  defense_points: z.coerce.number().min(0).max(1000),
  max_team_size: z.coerce.number().min(1).max(10),
})
```

提交时组装后端 `rules` 对象（其余字段用默认值）：`attack_points, defense_points, max_team_size`，`attack_mode:'fixed'` 等。`start_at/end_at` 空字符串转 `undefined`。`onSubmit(values)` 由父页面负责 API 调用。

- [ ] **Step 4: 实现 EventsPage**

- `useQuery(['admin-events'], eventsApi.list)`。
- 表格列：名称、状态（Badge）、报名模式、回合时长、开始时间、操作（查看）。
- 顶部“新建赛事”按钮展开 `EventForm`；提交 `eventsApi.create` → 成功后 `invalidateQueries(['admin-events'])`，关闭表单并 `navigate({to:'/admin/events/$eventId', params:{eventId:String(created.id)}})`。
- 错误显示 `ApiError.message`，`fields` 数组逐项显示。
- `isLoading` 骨架、空状态“还没有赛事”。
- 状态 Badge 颜色：draft muted、registration warning、ready success、running success、finished muted、archived muted。

- [ ] **Step 5: 运行测试/构建并提交**

```bash
pnpm -C web test && pnpm -C web exec tsc -b && pnpm -C web build
git add web/src/pages/admin web/src/router.tsx
git commit -m "feat: add admin events list and create form"
```

---

### Task 3: 赛事详情、设置、生命周期与预检报告

**Files:**
- Create: `web/src/pages/admin/EventDetailPage.tsx`
- Create: `web/src/pages/admin/EventSettings.tsx`
- Create: `web/src/pages/admin/PreflightReport.tsx`
- Create: `web/src/pages/admin/EventTabs.tsx`
- Test: `web/src/pages/admin/PreflightReport.test.tsx`
- Modify: `web/src/router.tsx`

**Interfaces:**
- Consumes: `eventsApi.get/update/preflight/transition`、`targetsApi`/`teamsApi`/`staffApi`（Task 4–6 组件）。
- Produces: 详情页与状态动作；`PreflightReport` 组件。

- [ ] **Step 1: 写预检报告组件测试**

`PreflightReport.test.tsx`：给定 `checks` 含 ok=false 与 warning=true，断言失败项显示红色文案、警告项显示黄色“警告”、全部 ok 时显示“全部通过”。

- [ ] **Step 2: 运行确认失败**

Run: `pnpm -C web test`
Expected: FAIL。

- [ ] **Step 3: 实现 PreflightReport 与动作映射**

`PreflightReport` 接收 `report?: PreflightReport`，列表渲染 `name/message`，`ok=false` 标红，`warning` 标黄，`report.ok` 显示总结。

动作映射（只显示当前状态允许的动作）：

```ts
export const actionsByStatus: Record<EventStatus, {action: string; label: string; danger?: boolean}[]> = {
  draft: [
    { action: 'open_registration', label: '开放报名' },
    { action: 'archive', label: '归档', danger: true },
  ],
  preflight: [
    { action: 'open_registration', label: '开放报名' },
    { action: 'ready', label: '进入待开赛' },
    { action: 'revert_draft', label: '返回草稿' },
  ],
  registration: [
    { action: 'ready', label: '冻结阵容' },
    { action: 'revert_draft', label: '返回草稿' },
  ],
  ready: [
    { action: 'start', label: '开始比赛' },
    { action: 'revert_draft', label: '返回草稿' },
  ],
  running: [
    { action: 'pause', label: '暂停' },
    { action: 'finish', label: '结束' },
  ],
  paused: [
    { action: 'resume', label: '继续' },
    { action: 'finish', label: '结束' },
  ],
  finished: [{ action: 'archive', label: '归档' }],
  archived: [],
}
```

`preflight` 按钮独立：调用 `eventsApi.preflight(id)` 显示报告；`transition('preflight')` 在 draft 状态下也应可用（后端校验），因此 draft 动作里加 `{action:'preflight', label:'运行预检并进入预检态'}`。注意后端 `preflight` 返回 400 带 checks；页面要展示 `ApiError` + checks（从错误响应中解析）。

- [ ] **Step 4: 实现详情页与设置**

- `useQuery(['event', id], eventsApi.get)`。
- 顶部：名称、状态 Badge、返回列表、删除按钮（仅 draft/archived，二次确认）。
- `EventSettings`：仅 `draft` 可编辑；复用 `EventForm`，提交 `eventsApi.update`，成功后失效 `['event',id]` 与 `['admin-events']`。
- 动作按钮：`useMutation` 调 `eventsApi.transition`；成功后失效 event/list；失败显示 `ApiError.message`，若错误体含 `checks` 则渲染 `PreflightReport`。
- Tabs：概览/靶机/队伍/Staff，状态保存在 `EventTabs`（`useState`）；靶机/队伍/Staff 组件由 Task 4–6 提供，未实现前显示空状态。
- 事件不存在（404）显示“赛事不存在”并返回按钮；403 显示无权限。

- [ ] **Step 5: 运行测试/构建并提交**

```bash
pnpm -C web test && pnpm -C web exec tsc -b && pnpm -C web build
git add web/src/pages/admin web/src/router.tsx
git commit -m "feat: add event detail, lifecycle actions, and preflight report"
```

---

### Task 4: 靶机列表与编辑

**Files:**
- Create: `web/src/pages/admin/TargetsPanel.tsx`
- Create: `web/src/pages/admin/TargetForm.tsx`
- Test: `web/src/pages/admin/TargetForm.test.tsx`

**Interfaces:**
- Consumes: `targetsApi`、`Event`、`ApiError`、共享表单组件。
- Produces: `TargetsPanel`（嵌入 Task 3 的 tabs）。

- [ ] **Step 1: 写 JSON 字段校验测试**

`TargetForm.test.tsx`：非法 `env` JSON（`"{bad"`）提交显示“环境变量必须是合法 JSON”；非法 `checker_config` 同理；合法脚本靶机提交一次。

- [ ] **Step 2: 运行确认失败**

Run: `pnpm -C web test`
Expected: FAIL。

- [ ] **Step 3: 实现 TargetForm**

字段：
`name, image, internal_port, env(JSON textarea), flag_delivery(select), flag_file_path, checker_type(select), checker_path, checker_config(JSON textarea), cpu_limit, memory_mb, pids_limit, attack_points, defense_points(可空), enabled(checkbox), order_index`。

Zod 校验基础字段；JSON 字段用 `superRefine` 解析对象（env 必须是 `Record<string,string>`；checker_config 必须是对象）。提交时 `JSON.stringify` 不带引号地放入请求体对象（后端接收 JSON 对象，不是字符串）：

```ts
body = { ...values, env: envObject, checker_config: configObject }
```

`flag_delivery=file` 时显示 `flag_file_path`；`checker` 时提示只能配 script；`builtin_http` 时显示 URL 模板提示。

- [ ] **Step 4: 实现 TargetsPanel**

- 仅 `event.status === 'draft'` 显示新增/编辑/删除；否则只读。
- 表格列：名称、镜像、端口、Checker、资源、分值、启用、操作。
- 新增/编辑用内联表单 Card；提交后失效 `['targets', eventId]` 与 `['event', eventId]`。
- 删除二次确认。
- 显示后端 `fields` 错误（`ApiError` 需携带 `fields`；若 `api` 只保留 message，扩展 `ApiError` 增加 `fields?: FieldError[]`）。

- [ ] **Step 5: 运行测试/构建并提交**

```bash
pnpm -C web test && pnpm -C web exec tsc -b && pnpm -C web build
git add web/src/pages/admin web/src/lib
git commit -m "feat: add admin target management UI"
```

---

### Task 5: 队伍列表、审批与 CSV 导入

**Files:**
- Create: `web/src/pages/admin/TeamsPanel.tsx`
- Test: `web/src/pages/admin/TeamsPanel.test.tsx`

**Interfaces:**
- Consumes: `teamsApi`、`ApiError`、`downloadText` helper。
- Produces: `TeamsPanel`。

- [ ] **Step 1: 写导入错误与成功分流测试**

`TeamsPanel.test.tsx`（mock `teamsApi`）：
- 导入成功返回 CSV 字符串 → 触发下载（mock `URL.createObjectURL`）并显示“已导入”；
- 导入失败抛 `ApiError` → 显示错误 message，不下载。

- [ ] **Step 2: 运行确认失败**

Run: `pnpm -C web test`
Expected: FAIL。

- [ ] **Step 3: 实现 TeamsPanel**

- `useQuery(['teams', eventId], teamsApi.list)`。
- 表格：队名、单位、成员数、状态 Badge、邀请码、操作。
- pending → “通过”“拒绝”按钮（`teamsApi.updateStatus`），成功后失效。
- 导入：`<input type=file accept=".csv,text/csv">`，`file.text()` → `teamsApi.importCsv`；成功把返回文本 Blob 下载为 `credentials.csv`；显示“已导入 N 支队伍”？后端只返回 CSV，无数量；显示“凭据文件已下载”。
- 导入失败：显示 `ApiError.message`；400 `invalid_csv` 可在 message 中包含行号。
- 事件非 `draft`/`registration` 时隐藏导入与审批（后端 409）。

`downloadText`：

```ts
export function downloadText(filename: string, text: string) {
  const blob = new Blob([text], { type: 'text/csv;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  a.click()
  URL.revokeObjectURL(url)
}
```

- [ ] **Step 4: 运行测试/构建并提交**

```bash
pnpm -C web test && pnpm -C web exec tsc -b && pnpm -C web build
git add web/src/pages/admin web/src/lib
git commit -m "feat: add team approval and CSV import UI"
```

---

### Task 6: 赛事 Staff 管理

**Files:**
- Create: `web/src/pages/admin/StaffPanel.tsx`
- Test: `web/src/pages/admin/StaffPanel.test.tsx`

**Interfaces:**
- Consumes: `staffApi`、`useMe`（判断平台管理员）。
- Produces: `StaffPanel`。

- [ ] **Step 1: 写权限与列表测试**

- 平台管理员看到添加表单；赛事 admin/referee 只看到列表（无添加/删除）。
- 添加 `referee` 成功后列表刷新。
- 删除后列表移除。

- [ ] **Step 2: 运行确认失败**

Run: `pnpm -C web test`
Expected: FAIL。

- [ ] **Step 3: 实现 StaffPanel**

- `useQuery(['staff', eventId], staffApi.list)`。
- 表格：用户名、角色、操作（平台管理员可删除）。
- 添加表单：用户名 + role select（admin/referee）；成功后清空并失效。
- 非平台管理员隐藏写操作（后端仍会 403）。
- 错误显示 `ApiError.message`。

- [ ] **Step 4: 运行测试/构建并提交**

```bash
pnpm -C web test && pnpm -C web exec tsc -b && pnpm -C web build
git add web/src/pages/admin
git commit -m "feat: add event staff management UI"
```

---

### Task 7: 集成、验收与文档

**Files:**
- Modify: `web/src/pages/admin/EventDetailPage.tsx`（挂载 Task 4–6 panels）
- Modify: `README.md`
- Test: `web/src/pages/admin/admin-flow.test.tsx`（可选组件级流程）
- Create: `docs/ui/m1-admin.md`（可选，若 README 足够则跳过）

**Interfaces:**
- Consumes: 所有页面与 API。
- Produces: 完整管理端导航与验收记录。

- [ ] **Step 1: 挂载 panels 并补导航**

`EventDetailPage` 的 tabs 渲染：
- 概览：设置 + 动作 + 预检
- 靶机：`TargetsPanel`
- 队伍：`TeamsPanel`
- Staff：`StaffPanel`

确保 tabs 在事件加载后渲染，事件 id 变化时重置到概览。

- [ ] **Step 2: 写组件级流程测试**

`admin-flow.test.tsx`：mock API 模块，渲染 EventsPage → 点击新建 → 填表 → 提交 → 断言 `eventsApi.create` 被调用；渲染 EventDetailPage（mock event）→ 点击“运行预检” → 断言报告项出现；TeamsPanel 导入成功触发下载。若 TanStack Router 测试成本过高，改为纯组件测试并说明。

- [ ] **Step 3: 运行完整前端检查**

```bash
pnpm -C web test
pnpm -C web exec tsc -b
pnpm -C web build
```

Expected: 全部 PASS。

- [ ] **Step 4: 真实后端人工/无头验收**

启动 dev DB/后端/前端（或复用现有 55432 DB）：

1. 管理员登录 → `/admin/events` 创建赛事（draft）。
2. 详情页配置一个 builtin HTTP 靶机（`internal_port=80`，URL 含 `{host}/{port}`）。
3. 队伍页导入 2 队 CSV，下载凭据。
4. 概览点“预检” → 报告全部 OK；点“预检并进入预检态” → 状态 preflight；点“进入待开赛” → ready。
5. 靶机页现在只读；尝试编辑被 UI 隐藏/后端 409。
6. Staff 页添加 referee，列表更新。

记录截图或 DOM 断言；若无浏览器环境，用 `curl` 验证 API 并说明 UI 仅组件测试。

- [ ] **Step 5: 更新 README**

增加“管理端 UI”：
- `/admin/events` 列表/创建；详情 tabs；预检报告；CSV 导入下载。
- 权限：平台管理员创建赛事/管理 staff；event admin 管理内容；referee 只读。
- 已知边界：M1 无容器/回合；2C/M3 接。

- [ ] **Step 6: 提交**

```bash
git add web README.md docs
git commit -m "feat: wire admin panels and document M1 UI"
```

---

## Acceptance

- [ ] `/admin/events` 可创建 draft 赛事并进入详情。
- [ ] 详情页显示状态、允许动作、预检报告；非 draft 时设置/靶机只读。
- [ ] 靶机表单拦截非法 JSON；后端字段错误逐项显示。
- [ ] 队伍审批与 CSV 导入可用；成功下载凭据，失败显示 JSON 错误。
- [ ] Staff 页按平台管理员/赛事角色正确显示操作。
- [ ] `pnpm -C web test`、`tsc -b`、`pnpm -C web build` 全绿。
- [ ] 真实后端流程（建赛→靶机→导入→预检→ready）在无头浏览器或手动验收通过。

## Spec Coverage（本计划）

| Spec 章节 | 覆盖 |
|---|---|
| 4 生命周期 | 状态展示、动作、预检报告 |
| 4.1 开赛向导 | 创建表单、设置、靶机、队伍导入、预检（UI 版） |
| 10 API | 全部 M1 管理端接口 |
| 11 前端 | 管理端页面、错误态、刷新、深色主题 |
| 12 安全 | 角色可见性、错误显示、CSV 下载 |
| 14 测试 | 组件测试、构建、真实流程验收 |
