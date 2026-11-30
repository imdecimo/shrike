# Shrike 管理端信息架构重构 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 把平台管理、赛事工作区、选手端拆成三层导航，赛事内按题目·靶机、参赛队伍、Staff、运维、审计、导出、设置分页。

**Architecture:** 在根路由下新增平台与赛事的侧栏布局；平台路由 `/admin/*` 由 `AdminLayout` 承载，赛事路由 `/admin/events/$eventId/*` 由 `EventLayout` 接管并替换平台侧栏；选手端 `/play/*` 由 `PlayerLayout` 承载。现有 Panel 组件全部复用，只新增承载页面、路由和角色导航。

**Tech Stack:** React 19、TanStack Router、TanStack Query、Vitest + Testing Library、Tailwind/shadcn 组件。

**Spec:** `docs/superpowers/specs/2026-12-01-shrike-admin-ia-design.md`

## Global Constraints

- 不修改后端 API、数据库或权限规则；所有请求路径保持现有值。
- 路由固定为：平台 `/admin`、`/admin/events`、`/admin/users`、`/admin/audit`；赛事 `/admin/events/$eventId/{overview,targets,teams,staff,ops,audit,export,settings}`；选手 `/play`、`/play/team`、`/play/scoreboard`。
- `/admin/events/$eventId` 重定向到 `/overview`；旧 `/admin/events/$eventId/live` 重定向到 `/ops`。
- 平台管理员看到全部平台入口；赛事 Staff 只看「赛事」；普通选手看不到任何管理入口。
- 登录后：`platform_admin` → `/admin`，其他用户 → `/play`。
- 每个任务结束必须跑 `pnpm -C web test`、`pnpm -C web build`，并保持 lint 无新增错误。
- 不引入新依赖。

## Review Focus

1. **旧链接**：`/admin/events/1`、`/admin/events/1/live` 必须落到新页面，不能 404。
2. **角色可见性**：普通选手不能看到管理侧栏或「管理」入口；Staff 只能看到自己参与的赛事。
3. **权限闪烁**：`useEventRole` 未完成时不能把管理员误判为只读，也不能让裁判看到可编辑控件。
4. **路由参数迁移**：`EventLivePage` 的 `useParams({ from: '/admin/events/$eventId/live' })` 必须全部替换，不能残留旧路径。
5. **导航一致性**：平台侧栏、赛事侧栏、选手导航不能同时出现；赛事布局内不能再出现平台侧栏。

---

### Task 1: 平台侧栏与路由骨架

**Files:**
- Create: `web/src/components/admin/AdminSidebar.tsx`
- Create: `web/src/components/admin/AdminLayout.tsx`
- Create: `web/src/pages/admin/PlatformOverviewPage.tsx`
- Create: `web/src/pages/admin/PlatformAuditPage.tsx`
- Modify: `web/src/lib/console.ts`（`audit` 的 `eventId` 改为可选）
- Modify: `web/src/router.tsx`
- Modify: `web/src/pages/LoginPage.tsx`
- Test: `web/src/components/admin/AdminSidebar.test.tsx`
- Test: `web/src/pages/admin/PlatformAuditPage.test.tsx`
- Test: `web/src/pages/LoginPage.test.tsx`

**Interfaces:**
- Produces: `AdminLayout`（平台路由布局）、`AdminSidebar({ isPlatformAdmin }: { isPlatformAdmin: boolean })`、`PlatformOverviewPage`、`PlatformAuditPage`。
- `consoleApi.audit(eventId: number | undefined, params: { action?: string; beforeId?: number; limit?: number })`。

- [ ] **Step 1: 写 AdminSidebar 的失败测试**

```tsx
// web/src/components/admin/AdminSidebar.test.tsx
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { AdminSidebar } from './AdminSidebar'

afterEach(cleanup)

describe('AdminSidebar', () => {
  it('shows all platform entries to platform admins', () => {
    render(<AdminSidebar isPlatformAdmin />)
    for (const label of ['概览', '赛事', '用户', '审计']) {
      expect(screen.getByRole('link', { name: label })).toBeInTheDocument()
    }
  })

  it('shows only events to event staff', () => {
    render(<AdminSidebar isPlatformAdmin={false} />)
    expect(screen.getByRole('link', { name: '赛事' })).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: '用户' })).toBeNull()
    expect(screen.queryByRole('link', { name: '审计' })).toBeNull()
  })
})
```

- [ ] **Step 2: 运行测试确认失败**

Run: `pnpm -C web exec vitest run src/components/admin/AdminSidebar.test.tsx`
Expected: FAIL，`AdminSidebar` 不存在。

- [ ] **Step 3: 实现 AdminSidebar 与 AdminLayout**

```tsx
// web/src/components/admin/AdminSidebar.tsx
import { Link } from '@tanstack/react-router'

const linkClass =
  'block rounded-lg px-3 py-2 text-sm text-slate-300 transition-colors hover:bg-white/5 hover:text-cyan-300 data-[status=active]:bg-cyan-400/10 data-[status=active]:text-cyan-300'

export function AdminSidebar({ isPlatformAdmin }: { isPlatformAdmin: boolean }) {
  return (
    <aside className="w-48 shrink-0 border-r border-white/10 px-3 py-4">
      <p className="px-3 pb-2 text-xs font-medium tracking-wide text-slate-500">平台管理</p>
      <nav className="space-y-1">
        {isPlatformAdmin ? (
          <Link to="/admin" activeOptions={{ exact: true }} className={linkClass}>
            概览
          </Link>
        ) : null}
        <Link to="/admin/events" className={linkClass}>
          赛事
        </Link>
        {isPlatformAdmin ? (
          <>
            <Link to="/admin/users" className={linkClass}>
              用户
            </Link>
            <Link to="/admin/audit" className={linkClass}>
              审计
            </Link>
          </>
        ) : null}
      </nav>
    </aside>
  )
}
```

```tsx
// web/src/components/admin/AdminLayout.tsx
import { Navigate, Outlet, useRouterState } from '@tanstack/react-router'
import { useMe } from '@/lib/auth'
import { AdminSidebar } from './AdminSidebar'

const platformOnly = ['/admin', '/admin/users', '/admin/audit']

export function AdminLayout() {
  const pathname = useRouterState({ select: (state) => state.location.pathname })
  const me = useMe()

  if (me.isLoading) return <p className="p-6 text-sm text-slate-400">正在加载…</p>
  if (!me.data) return <Navigate to="/login" />

  const isPlatformAdmin = me.data.user.role === 'platform_admin'
  if (!isPlatformAdmin && platformOnly.some((p) => pathname === p || pathname.startsWith(`${p}/`))) {
    return <Navigate to="/admin/events" />
  }

  // 赛事工作区由 EventLayout 自己提供侧栏（Task 2）；这里先跳过平台侧栏。
  if (/^\/admin\/events\/[^/]+/.test(pathname)) {
    return <Outlet />
  }

  return (
    <div className="flex min-h-[70vh]">
      <AdminSidebar isPlatformAdmin={isPlatformAdmin} />
      <div className="min-w-0 flex-1 p-6">
        <Outlet />
      </div>
    </div>
  )
}
```

- [ ] **Step 4: 把平台页面接到新布局**

```tsx
// web/src/pages/admin/PlatformOverviewPage.tsx
import { Link } from '@tanstack/react-router'
import { useMe } from '@/lib/auth'

export function PlatformOverviewPage() {
  const me = useMe()
  return (
    <section className="space-y-6">
      <div>
        <h1 className="text-2xl font-semibold">平台概览</h1>
        <p className="mt-1 text-sm text-slate-400">
          已登录为 {me.data?.user.username}（{me.data?.user.role}）。
        </p>
      </div>
      <div className="rounded-xl border border-white/10 bg-white/5 p-6">
        <p className="text-slate-300">平台基础服务运行正常。</p>
        <Link to="/admin/events" className="mt-3 inline-block text-sm text-cyan-300 hover:underline">
          进入赛事管理 →
        </Link>
      </div>
    </section>
  )
}
```

- [ ] **Step 5: 实现平台审计页与可选 eventId**

把 `consoleApi.audit` 的签名改为 `eventId: number | undefined`，并在构造 query 时仅当 `eventId !== undefined` 才设置 `event_id`：

```ts
audit: (eventId: number | undefined, params: { action?: string; beforeId?: number; limit?: number }) => {
  const query = new URLSearchParams({
    action: params.action ?? '',
    before_id: String(params.beforeId ?? 0),
    limit: String(params.limit ?? 50),
  })
  if (eventId !== undefined) query.set('event_id', String(eventId))
  return api<{ entries: AuditEntry[]; next_before_id: number | null }>(`/admin/audit?${query.toString()}`)
},
```

`PlatformAuditPage` 用赛事 `<Select>`（可选「全部赛事」）和动作输入调用 `consoleApi.audit(selectedEventId || undefined, ...)`，渲染与 `AuditPanel` 相同的表格。测试：

```tsx
// web/src/pages/admin/PlatformAuditPage.test.tsx
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { PlatformAuditPage } from './PlatformAuditPage'

afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.unstubAllGlobals() })

const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })

it('loads global audit without an event filter', async () => {
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input)
    if (url.startsWith('/api/admin/events')) return json({ events: [] })
    if (url.startsWith('/api/admin/audit')) return json({ entries: [{ id: 1, action: 'auth.login.success', actor_username: 'decimo', detail: null, ip: '', created_at: '2026-12-01T00:00:00Z' }], next_before_id: null })
    return new Response('not found', { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(<QueryClientProvider client={qc}><PlatformAuditPage /></QueryClientProvider>)
  expect(await screen.findByText('auth.login.success')).toBeInTheDocument()
  expect(fetchMock.mock.calls.some(([u]) => String(u).includes('/api/admin/audit?'))).toBe(true)
})
```

- [ ] **Step 6: 重排路由并修改登录跳转**

`router.tsx` 把平台路由改为嵌套：

```tsx
const adminRoute = createRoute({ getParentRoute: () => rootRoute, path: '/admin', component: AdminLayout })
const adminIndexRoute = createRoute({ getParentRoute: () => adminRoute, path: '/', component: PlatformOverviewPage })
const adminUsersRoute = createRoute({ getParentRoute: () => adminRoute, path: '/users', component: UsersPage })
const adminAuditRoute = createRoute({ getParentRoute: () => adminRoute, path: '/audit', component: PlatformAuditPage })
const adminEventsRoute = createRoute({ getParentRoute: () => adminRoute, path: '/events', component: EventsPage })
const adminEventDetailRoute = createRoute({ getParentRoute: () => adminRoute, path: '/events/$eventId', component: EventDetailPage })
const adminEventLiveRoute = createRoute({ getParentRoute: () => adminRoute, path: '/events/$eventId/live', component: EventLivePage })
```

`LoginPage` 的登录成功分支改为读取响应角色：

```ts
const res = await api<{ user: { role: string } }>('/auth/login', {
  method: 'POST',
  body: JSON.stringify({ username, password }),
})
await queryClient.invalidateQueries({ queryKey: ['me'] })
await navigate({ to: res.user.role === 'platform_admin' ? '/admin' : '/play' })
```

更新 `LoginPage.test.tsx`：管理员用例仍断言 `/admin`，新增选手用例断言 `/play`。

- [ ] **Step 7: 运行测试与构建**

Run: `pnpm -C web exec vitest run src/components/admin/AdminSidebar.test.tsx src/pages/admin/PlatformAuditPage.test.tsx src/pages/LoginPage.test.tsx`
Expected: PASS。
Run: `pnpm -C web build`
Expected: 成功。

- [ ] **Step 8: 提交**

```bash
git add web/src/components/admin web/src/pages/admin/PlatformOverviewPage.tsx web/src/pages/admin/PlatformAuditPage.tsx web/src/pages/LoginPage.tsx web/src/pages/LoginPage.test.tsx web/src/lib/console.ts web/src/router.tsx
git commit -m "feat: add platform admin layout"
```

---

### Task 2: 赛事侧栏、事件上下文与页面拆分

**Files:**
- Create: `web/src/components/admin/EventContext.tsx`
- Create: `web/src/components/admin/EventSidebar.tsx`
- Create: `web/src/components/admin/EventLayout.tsx`
- Create: `web/src/components/admin/EventHeader.tsx`
- Create: `web/src/pages/admin/EventOverviewPage.tsx`
- Create: `web/src/pages/admin/EventTargetsPage.tsx`
- Create: `web/src/pages/admin/EventTeamsPage.tsx`
- Create: `web/src/pages/admin/EventStaffPage.tsx`
- Create: `web/src/pages/admin/EventOpsPage.tsx`
- Create: `web/src/pages/admin/EventAuditPage.tsx`
- Create: `web/src/pages/admin/EventExportPage.tsx`
- Create: `web/src/pages/admin/EventSettingsPage.tsx`
- Modify: `web/src/router.tsx`
- Modify: `web/src/pages/admin/EventLivePage.tsx`（改为使用事件上下文）
- Delete: `web/src/pages/admin/EventTabs.tsx`
- Delete: `web/src/pages/admin/EventTabs.test.tsx`
- Test: `web/src/components/admin/EventSidebar.test.tsx`
- Test: `web/src/components/admin/EventLayout.test.tsx`

**Interfaces:**
- `EventContextValue = { event: Event; role: EventRole; roleLoading: boolean; canWrite: boolean; canManageEvent: boolean; canManageStaff: boolean }`
- `useEventContext(): EventContextValue`，只能在 `EventLayout` 子树中使用。
- `EventLayout` 读取 `useParams({ from: '/admin/events/$eventId' })`，负责取赛事、角色、403/404 与生命周期操作。

- [ ] **Step 1: 写赛事侧栏的失败测试**

```tsx
// web/src/components/admin/EventSidebar.test.tsx
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { EventSidebar } from './EventSidebar'

afterEach(cleanup)

it('renders every event workspace entry', () => {
  render(<EventSidebar eventId={7} />)
  for (const label of ['概览', '题目·靶机', '参赛队伍', 'Staff', '运维台', '审计', '导出', '设置']) {
    expect(screen.getByRole('link', { name: label })).toBeInTheDocument()
  }
})
```

- [ ] **Step 2: 实现 EventSidebar 与 EventContext**

```tsx
// web/src/components/admin/EventSidebar.tsx
import { Link } from '@tanstack/react-router'

const linkClass =
  'block rounded-lg px-3 py-2 text-sm text-slate-300 transition-colors hover:bg-white/5 hover:text-cyan-300 data-[status=active]:bg-cyan-400/10 data-[status=active]:text-cyan-300'

const items = [
  { to: '/admin/events/$eventId/overview', label: '概览' },
  { to: '/admin/events/$eventId/targets', label: '题目·靶机' },
  { to: '/admin/events/$eventId/teams', label: '参赛队伍' },
  { to: '/admin/events/$eventId/staff', label: 'Staff' },
  { to: '/admin/events/$eventId/ops', label: '运维台' },
  { to: '/admin/events/$eventId/audit', label: '审计' },
  { to: '/admin/events/$eventId/export', label: '导出' },
  { to: '/admin/events/$eventId/settings', label: '设置' },
] as const

export function EventSidebar({ eventId }: { eventId: number }) {
  const id = String(eventId)
  return (
    <aside className="w-48 shrink-0 border-r border-white/10 px-3 py-4">
      <p className="px-3 pb-2 text-xs font-medium tracking-wide text-slate-500">赛事工作区</p>
      <nav className="space-y-1">
        {items.map((item) => (
          <Link key={item.to} to={item.to} params={{ eventId: id }} className={linkClass}>
            {item.label}
          </Link>
        ))}
      </nav>
    </aside>
  )
}
```

```tsx
// web/src/components/admin/EventContext.tsx
import { createContext, useContext, type ReactNode } from 'react'
import type { Event } from '@/lib/types'
import type { EventRole } from '@/lib/eventRole'

export type EventContextValue = {
  event: Event
  role: EventRole
  roleLoading: boolean
  canWrite: boolean
  canManageEvent: boolean
  canManageStaff: boolean
}

const EventContext = createContext<EventContextValue | null>(null)

export function EventProvider({ value, children }: { value: EventContextValue; children: ReactNode }) {
  return <EventContext.Provider value={value}>{children}</EventContext.Provider>
}

export function useEventContext(): EventContextValue {
  const value = useContext(EventContext)
  if (!value) throw new Error('useEventContext must be used inside EventLayout')
  return value
}
```

- [ ] **Step 3: 实现 EventLayout 与 EventHeader**

`EventLayout` 负责：取 `eventsApi.get(id)`、`useEventRole(id)`、403/404/加载态、重定向判断、渲染 `EventHeader` + `EventSidebar` + `<Outlet/>`，并用 `EventProvider` 包住。`EventHeader` 从 `EventDetailPage` 抽取：返回赛事列表、赛事名/状态、生命周期操作、预检报告、删除按钮；具体 JSX 直接移动 `web/src/pages/admin/EventDetailPage.tsx:236-330` 的对应片段，改用 `useEventContext()` 提供的数据与 mutation。

`EventLayout` 结构：

```tsx
export function EventLayout() {
  const { eventId } = useParams({ from: '/admin/events/$eventId' })
  const id = Number(eventId)
  const eventQuery = useQuery({ queryKey: ['event', id], queryFn: () => eventsApi.get(id), enabled: id > 0, retry: false })
  const { role, isLoading: roleLoading } = useEventRole(id)

  if (!Number.isInteger(id) || id <= 0) return <EventNotFound />
  if (eventQuery.isLoading) return <p className="p-6 text-sm text-slate-400">正在加载赛事…</p>
  if (eventQuery.isError) return <EventAccessError error={eventQuery.error} />

  const event = eventQuery.data!
  const canManageEvent = role === 'platform_admin' || role === 'admin'
  const canManageStaff = role === 'platform_admin' && !roleLoading
  const value = {
    event,
    role,
    roleLoading,
    canWrite: canManageEvent && !roleLoading,
    canManageEvent,
    canManageStaff,
  }

  return (
    <EventProvider value={value}>
      <div className="space-y-4">
        <EventHeader />
        <div className="flex min-h-[60vh]">
          <EventSidebar eventId={event.id} />
          <div className="min-w-0 flex-1 p-6"><Outlet /></div>
        </div>
      </div>
    </EventProvider>
  )
}
```

- [ ] **Step 4: 拆出八个页面**

每个页面只做“取上下文 + 渲染现有 Panel”：

- `EventOverviewPage`：移动 `EventDetailPage.tsx:85-116` 的 `EventOverview` 卡片。
- `EventTargetsPage`：`<TargetsPanel eventId={event.id} editable={canManageEvent && event.status === 'draft'} readOnlyNotice={...} />`。
- `EventTeamsPage`：`<TeamsPanel key={event.id} eventId={event.id} status={event.status} canManage={canWrite} />`。
- `EventStaffPage`：`<StaffPanel eventId={event.id} />`。
- `EventOpsPage`：把 `EventLivePage` 的全部内容移动过来，路由参数改为 `const { event } = useEventContext()`，删除 `useParams('/live')` 与重复的 `useEventRole`。
- `EventAuditPage`：`<AuditPanel eventId={event.id} />`。
- `EventExportPage`：`<ExportButtons eventId={event.id} />` 加一段导出说明。
- `EventSettingsPage`：`<EventSettings event={event} editable={canManageEvent} loading={roleLoading} />`。

- [ ] **Step 5: 重排路由并加重定向**

删除旧的扁平 `adminEventDetailRoute` 与 `adminEventLiveRoute` 注册，在 `adminRoute` 下新增赛事子路由（`/live` 用重定向组件保留）：

```tsx
const eventLayoutRoute = createRoute({ getParentRoute: () => adminRoute, path: '/events/$eventId', component: EventLayout })
const eventOverviewRoute = createRoute({ getParentRoute: () => eventLayoutRoute, path: '/overview', component: EventOverviewPage })
const eventTargetsRoute = createRoute({ getParentRoute: () => eventLayoutRoute, path: '/targets', component: EventTargetsPage })
const eventTeamsRoute = createRoute({ getParentRoute: () => eventLayoutRoute, path: '/teams', component: EventTeamsPage })
const eventStaffRoute = createRoute({ getParentRoute: () => eventLayoutRoute, path: '/staff', component: EventStaffPage })
const eventOpsRoute = createRoute({ getParentRoute: () => eventLayoutRoute, path: '/ops', component: EventOpsPage })
const eventAuditRoute = createRoute({ getParentRoute: () => eventLayoutRoute, path: '/audit', component: EventAuditPage })
const eventExportRoute = createRoute({ getParentRoute: () => eventLayoutRoute, path: '/export', component: EventExportPage })
const eventSettingsRoute = createRoute({ getParentRoute: () => eventLayoutRoute, path: '/settings', component: EventSettingsPage })
```

重定向组件：

```tsx
function EventOverviewRedirect() {
  const { eventId } = useParams({ from: '/admin/events/$eventId' })
  return <Navigate to="/admin/events/$eventId/overview" params={{ eventId }} replace />
}
function EventLiveRedirect() {
  const { eventId } = useParams({ from: '/admin/events/$eventId/live' })
  return <Navigate to="/admin/events/$eventId/ops" params={{ eventId }} replace />
}
```

- [ ] **Step 6: 跑赛事侧栏与布局测试**

```tsx
// web/src/components/admin/EventLayout.test.tsx
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  Outlet, RouterProvider, createMemoryHistory, createRootRoute, createRoute, createRouter,
} from '@tanstack/react-router'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { EventLayout } from './EventLayout'

afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.unstubAllGlobals() })

const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })
const event = {
  id: 7, name: 'E2E CTF', description: '', status: 'running', registration_mode: 'open_approval',
  start_at: null, end_at: null, round_duration_seconds: 120, flag_format: 'flag', public_scoreboard: true,
  rules: { attack_points: 50, defense_points: 30, down_penalty: 0, attack_mode: 'fixed', checker_retries: 2, checker_grace_seconds: 30, show_own_flag: true, self_reset: 'off', max_team_size: 4, teardown_delay_seconds: 600 },
  created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-01T00:00:00Z',
}

function renderEvent(path: string) {
  const rootRoute = createRootRoute({ component: Outlet })
  const layoutRoute = createRoute({ getParentRoute: () => rootRoute, path: '/admin/events/$eventId', component: EventLayout })
  const overviewRoute = createRoute({ getParentRoute: () => layoutRoute, path: '/overview', component: () => <p>概览内容</p> })
  const opsRoute = createRoute({ getParentRoute: () => layoutRoute, path: '/ops', component: () => <p>运维内容</p> })
  const router = createRouter({
    routeTree: rootRoute.addChildren([layoutRoute.addChildren([overviewRoute, opsRoute])]),
    history: createMemoryHistory({ initialEntries: [path] }),
    scrollRestoration: false,
  })
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(<QueryClientProvider client={qc}><RouterProvider router={router} /></QueryClientProvider>)
}

describe('EventLayout', () => {
  it('renders the event header and all workspace links', async () => {
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input)
      if (url === '/api/admin/events/7') return json(event)
      if (url === '/api/admin/events/7/staff') return json({ staff: [] })
      return new Response('not found', { status: 404 })
    }))
    renderEvent('/admin/events/7/overview')
    expect(await screen.findByText('E2E CTF')).toBeInTheDocument()
    for (const label of ['概览', '题目·靶机', '参赛队伍', 'Staff', '运维台', '审计', '导出', '设置']) {
      expect(screen.getByRole('link', { name: label })).toBeInTheDocument()
    }
  })
})
```

`/live` 重定向单独在 `router` 层用 `EventLiveRedirect` 实现；在浏览器/手工验收中打开旧地址确认落到 `/ops`。

Run: `pnpm -C web exec vitest run src/components/admin/EventSidebar.test.tsx src/components/admin/EventLayout.test.tsx`
Expected: PASS。

- [ ] **Step 7: 提交**

```bash
git add web/src/components/admin web/src/pages/admin/Event*.tsx web/src/router.tsx
git rm web/src/pages/admin/EventTabs.tsx web/src/pages/admin/EventTabs.test.tsx
git commit -m "feat: split event workspace into sections"
```

---

### Task 3: 选手端布局与角色导航

**Files:**
- Create: `web/src/components/PlayerLayout.tsx`
- Modify: `web/src/components/AppShell.tsx`
- Modify: `web/src/router.tsx`
- Modify: `web/src/pages/LoginPage.tsx`（若 Task 1 未完成）
- Test: `web/src/components/AppShell.test.tsx`
- Test: `web/src/components/PlayerLayout.test.tsx`

**Interfaces:**
- `PlayerLayout` 渲染选手导航「比赛 / 我的队伍 / 实时榜单」和 `<Outlet/>`。
- `AppShell` 顶部栏按路径与角色显示：平台区、选手区、认证页三种导航。

- [ ] **Step 1: 写选手导航与角色入口测试**

`PlayerLayout.test.tsx`：

```tsx
import { RouterProvider, createMemoryHistory, createRootRoute, createRoute, createRouter } from '@tanstack/react-router'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { PlayerLayout } from './PlayerLayout'

afterEach(cleanup)

it('shows only player entries', async () => {
  const rootRoute = createRootRoute({ component: PlayerLayout })
  const indexRoute = createRoute({ getParentRoute: () => rootRoute, path: '/', component: () => <p>比赛页</p> })
  const router = createRouter({
    routeTree: rootRoute.addChildren([indexRoute]),
    history: createMemoryHistory({ initialEntries: ['/'] }),
    scrollRestoration: false,
  })
  render(<RouterProvider router={router} />)
  for (const label of ['比赛', '我的队伍', '实时榜单']) {
    expect(await screen.findByRole('link', { name: label })).toBeInTheDocument()
  }
  expect(screen.queryByRole('link', { name: '用户' })).toBeNull()
})
```

`AppShell.test.tsx` 增加（`renderShell` 只渲染根布局的顶部栏，选手导航在 `PlayerLayout`，所以这里只断言没有管理入口）：

```tsx
it('hides the admin link from players', async () => {
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input)
    if (url === '/api/auth/me') return jsonResponse({ user: { id: 2, username: 'alice', role: 'user' }, csrf_token: 'c' })
    if (url === '/api/admin/events') return jsonResponse({ events: [] })
    return new Response('not found', { status: 404 })
  }))
  renderShell()
  expect(await screen.findByText('alice')).toBeInTheDocument()
  expect(screen.queryByRole('link', { name: '管理' })).toBeNull()
})
```

- [ ] **Step 2: 实现 PlayerLayout**

```tsx
import { Link, Outlet } from '@tanstack/react-router'

export function PlayerLayout() {
  return (
    <div className="space-y-6">
      <nav className="flex gap-5 border-b border-white/10 pb-3 text-sm">
        <Link to="/play" activeOptions={{ exact: true }} className="text-slate-300 hover:text-cyan-300 data-[status=active]:text-cyan-300">比赛</Link>
        <Link to="/play/team" className="text-slate-300 hover:text-cyan-300 data-[status=active]:text-cyan-300">我的队伍</Link>
        <Link to="/play/scoreboard" className="text-slate-300 hover:text-cyan-300 data-[status=active]:text-cyan-300">实时榜单</Link>
      </nav>
      <Outlet />
    </div>
  )
}
```

- [ ] **Step 3: 改 AppShell**

`AppShell` 保留品牌、用户名、修改密码、退出登录；按 `pathname` 分支：

- `pathname.startsWith('/screen')` → 只渲染 `<Outlet/>`。
- `pathname.startsWith('/admin')` → 顶部只显示「选手视图」链接和用户操作，不显示选手导航。
- 其他已登录页面 → 显示「选手视图」导航由 `PlayerLayout` 负责，顶部显示「管理」链接：
  - `me.data.user.role === 'platform_admin'` → `/admin`。
  - 其他用户：`useQuery({ queryKey: ['admin-events'], queryFn: eventsApi.list, enabled: !!me.data && me.data.user.role !== 'platform_admin' })`，仅当 `events.length > 0` 时显示 `/admin`。
- 未登录 → 显示「登录」链接。

选手端「管理」链接使用 `Link to="/admin"`；赛事 Staff 进入后由 `AdminLayout` 落到 `/admin/events`。

- [ ] **Step 4: 把选手路由嵌套到 PlayerLayout**

```tsx
const playLayoutRoute = createRoute({ getParentRoute: () => rootRoute, path: '/play', component: PlayerLayout })
const playRoute = createRoute({ getParentRoute: () => playLayoutRoute, path: '/', component: PlayPage })
const playTeamRoute = createRoute({ getParentRoute: () => playLayoutRoute, path: '/team', component: PlayTeamPage })
const playScoreboardRoute = createRoute({ getParentRoute: () => playLayoutRoute, path: '/scoreboard', component: PlayScoreboardPage })
```

- [ ] **Step 5: 跑测试与构建**

Run: `pnpm -C web exec vitest run src/components/AppShell.test.tsx src/components/PlayerLayout.test.tsx`
Expected: PASS。
Run: `pnpm -C web test && pnpm -C web build`
Expected: 全部通过。

- [ ] **Step 6: 提交**

```bash
git add web/src/components/AppShell.tsx web/src/components/PlayerLayout.tsx web/src/router.tsx web/src/components/AppShell.test.tsx web/src/components/PlayerLayout.test.tsx
git commit -m "feat: separate player navigation from admin"
```

---

### Task 4: 清理旧页面与测试、补文档

**Files:**
- Delete: `web/src/pages/admin/EventDetailPage.tsx`
- Delete: `web/src/pages/admin/EventDetailPage.test.tsx`
- Modify: `web/src/pages/admin/admin-flow.test.tsx`
- Modify: `README.md`
- Modify: `docs/superpowers/specs/2026-12-01-shrike-admin-ia-design.md`（状态改为已实现，如有偏差同步）

- [ ] **Step 1: 删除旧赛事详情页**

确认无引用：

```bash
grep -rn "EventDetailPage\|EventTabs" web/src
```

Expected: 只剩待删除文件本身。

删除两个文件；把 `EventDetailPage.test.tsx` 里仍有效的生命周期/设置/靶机断言迁移到 `EventLayout.test.tsx` 或对应页面测试，不保留重复测试。

- [ ] **Step 2: 更新 admin-flow 测试**

`admin-flow.test.tsx` 中的路由树改为新的嵌套结构：`/admin` → `PlatformOverviewPage`、`/admin/events` → `EventsPage`、`/admin/events/$eventId` → `EventLayout` 子页面。保留原有断言（创建赛事、进入详情、生命周期、导入队伍），只替换组件和路径。

- [ ] **Step 3: 更新 README**

在 M5C/管理端相关章节补一段：

```markdown
管理端分为平台区与赛事区：平台区 `/admin`（概览、赛事、用户、审计），赛事区 `/admin/events/:id/{overview,targets,teams,staff,ops,audit,export,settings}`；选手端 `/play` 只保留比赛、我的队伍、实时榜单。旧 `/admin/events/:id/live` 会重定向到 `/ops`。
```

- [ ] **Step 4: 全量验证**

```bash
pnpm -C web test
pnpm -C web build
pnpm -C web lint
```

Expected: 测试全过，build 成功，lint 无新增错误。

- [ ] **Step 5: 提交**

```bash
git add -A web/src README.md docs/superpowers/specs/2026-12-01-shrike-admin-ia-design.md
git commit -m "refactor: finish admin IA cleanup"
```

---

### Task 5: 部署到 192.168.239.92 并验收

**Files:** 无仓库改动；部署产物在远端 `~/shrike/deploy`。

- [ ] **Step 1: 构建并传输镜像**

```bash
cd /home/decimo/awd_platform/shrike
pnpm -C web build
CGO_ENABLED=0 go build -trimpath -o /tmp/shrike-ia/platform ./cmd/server
printf 'FROM shrike:m2\nCOPY platform /platform\n' > /tmp/shrike-ia/Dockerfile
cd /tmp/shrike-ia && docker build -q -t shrike-platform:latest .
docker save shrike-platform:latest | gzip -1 | ssh aurora@192.168.239.92 'gunzip | docker load'
```

（SSH 密码按现有运维方式提供；不要把密码写入仓库。）

- [ ] **Step 2: 重启远程平台**

```bash
ssh aurora@192.168.239.92 'cd ~/shrike/deploy && docker compose -p shrike -f docker-compose.yml -f docker-compose.override.yml up -d --no-build --force-recreate platform'
```

- [ ] **Step 3: 远端验收**

```bash
curl -sS http://192.168.239.92/healthz
curl -sS -o /dev/null -w '%{http_code}\n' http://192.168.239.92/admin
curl -sS -o /dev/null -w '%{http_code}\n' http://192.168.239.92/admin/events
curl -sS -o /dev/null -w '%{http_code}\n' http://192.168.239.92/play
```

Expected: healthz `{"status":"ok"}`；三个页面 200。手工核对平台侧栏、赛事侧栏、选手端导航与旧 `/live` 重定向。

- [ ] **Step 4: 报告**

在最终回复中列出：平台侧栏、赛事侧栏、选手导航、旧链接重定向、测试结果与部署 URL。不伪造浏览器操作结果；如未实际点击，只报告 HTTP 与构建/测试证据。
