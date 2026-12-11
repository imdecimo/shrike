import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  Navigate,
  Outlet,
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  useParams,
} from '@tanstack/react-router'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { EventLayout } from '@/components/admin/EventLayout'
import type { Event, Target, Team } from '@/lib/types'
import { EventOverviewPage } from './EventOverviewPage'
import { EventTargetsPage } from './EventTargetsPage'
import { EventTeamsPage } from './EventTeamsPage'
import { EventsPage } from './EventsPage'
import { PlatformOverviewPage } from './PlatformOverviewPage'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  Reflect.deleteProperty(URL, 'createObjectURL')
  Reflect.deleteProperty(URL, 'revokeObjectURL')
})

function sampleEvent(overrides: Partial<Event> = {}): Event {
  return {
    id: 1,
    name: '集成赛',
    description: '',
    status: 'draft',
    registration_mode: 'closed',
    start_at: null,
    end_at: null,
    round_duration_seconds: 300,
    rules: {
      attack_points: 50,
      defense_points: 30,
      down_penalty: 0,
      attack_mode: 'fixed',
      checker_retries: 2,
      checker_grace_seconds: 30,
      show_own_flag: true,
      self_reset: 'off',
      max_team_size: 4,
      teardown_delay_seconds: 600,
    },
    flag_format: 'flag',
    public_scoreboard: true,
    screen_token: 'token',
    created_by: 1,
    created_at: '2026-11-01T00:00:00Z',
    updated_at: '2026-11-01T00:00:00Z',
    ...overrides,
  }
}

function sampleTarget(overrides: Partial<Target> = {}): Target {
  return {
    id: 7,
    event_id: 1,
    name: 'web',
    description: '',
    image: 'nginx:1.27',
    internal_port: 80,
    env: {},
    flag_delivery: 'none',
    flag_file_path: '',
    checker_type: 'builtin_http',
    checker_path: '',
    checker_config: {
      url: 'http://{host}:{port}/healthz',
      method: 'GET',
      expected_status: [200],
      timeout_ms: 2000,
    },
    cpu_limit: 0.5,
    memory_mb: 256,
    pids_limit: 128,
    attack_points: 50,
    defense_points: null,
    enabled: true,
    order_index: 0,
    ssh_enabled: false,
    ssh_port: null,
    ssh_user: 'root',
    created_at: '2026-11-01T00:00:00Z',
    updated_at: '2026-11-01T00:00:00Z',
    ...overrides,
  }
}

function sampleTeam(overrides: Partial<Team> = {}): Team {
  return {
    id: 5,
    event_id: 1,
    name: 'Blue Team',
    affiliation: '计算机学院',
    invite_code: 'invite-blue',
    status: 'approved',
    member_count: 1,
    created_at: '2026-11-01T00:00:00Z',
    updated_at: '2026-11-01T00:00:00Z',
    ...overrides,
  }
}

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

const credentials = 'username,password,team\nalice,secret-blue,Blue Team\ndave,secret-red,Red Team\n'
const rosterCsv =
  'team_name,affiliation,captain_username,member_usernames\nBlue Team,计算机学院,alice,\nRed Team,软件学院,dave,\n'

function mockDownload() {
  const createObjectURL = vi.fn((_blob: Blob) => 'blob:credentials')
  const revokeObjectURL = vi.fn()
  Object.defineProperty(URL, 'createObjectURL', {
    configurable: true,
    writable: true,
    value: createObjectURL,
  })
  Object.defineProperty(URL, 'revokeObjectURL', {
    configurable: true,
    writable: true,
    value: revokeObjectURL,
  })
  const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
  return { createObjectURL, revokeObjectURL, click }
}

type FakeBackend = {
  events: Event[]
  targets: Target[]
  teams: Team[]
  createdPayloads: Record<string, unknown>[]
}

function stubBackend(): { fetchMock: ReturnType<typeof vi.fn>; backend: FakeBackend } {
  const backend: FakeBackend = { events: [], targets: [], teams: [], createdPayloads: [] }

  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    const method = (init?.method ?? 'GET').toUpperCase()
    const eventId = 1

    if (url === '/api/auth/me') {
      return jsonResponse({
        user: { id: 1, username: 'root', role: 'platform_admin' },
        csrf_token: 'csrf-token',
      })
    }
    if (url === '/api/admin/events' && method === 'GET') {
      return jsonResponse({ events: backend.events })
    }
    if (url === '/api/admin/events' && method === 'POST') {
      const payload = JSON.parse(String(init?.body)) as Record<string, unknown>
      backend.createdPayloads.push(payload)
      const event = sampleEvent({ name: String(payload.name) })
      backend.events.push(event)
      return jsonResponse(event, 201)
    }
    if (url === `/api/admin/events/${eventId}` && method === 'GET') {
      const event = backend.events[0]
      return event ? jsonResponse(event) : jsonResponse({}, 404)
    }
    if (url === `/api/admin/events/${eventId}/targets` && method === 'GET') {
      return jsonResponse({ targets: backend.targets })
    }
    if (url === `/api/admin/events/${eventId}/teams` && method === 'GET') {
      return jsonResponse({ teams: backend.teams })
    }
    if (url === `/api/admin/events/${eventId}/teams/import` && method === 'POST') {
      const csv = String(init?.body ?? '')
      backend.teams = [
        sampleTeam(),
        sampleTeam({ id: 6, name: 'Red Team', affiliation: '软件学院', invite_code: 'invite-red' }),
      ]
      expect(csv).toBe(rosterCsv)
      return new Response(credentials, {
        status: 201,
        headers: { 'Content-Type': 'text/csv; charset=utf-8' },
      })
    }
    if (url === `/api/admin/events/${eventId}/preflight` && method === 'POST') {
      return jsonResponse({
        ok: true,
        checks: [
          { name: 'event', ok: true, message: '集成赛' },
          { name: 'public_host', ok: true, message: '127.0.0.1' },
          { name: 'targets', ok: true, message: '1/1 个靶机已启用' },
          { name: 'target:web', ok: true, message: 'ok' },
          { name: 'teams', ok: true, message: '2 支队伍' },
        ],
      })
    }
    return new Response('not found', { status: 404 })
  })

  vi.stubGlobal('fetch', fetchMock)
  return { fetchMock, backend }
}

function EventIndexRedirect() {
  const { eventId } = useParams({ from: '/admin/events/$eventId' })
  return <Navigate to="/admin/events/$eventId/overview" params={{ eventId }} replace />
}

function renderAdminFlow() {
  const rootRoute = createRootRoute({ component: Outlet })
  const adminRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/admin',
    component: Outlet,
  })
  const platformRoute = createRoute({
    getParentRoute: () => adminRoute,
    path: '/',
    component: PlatformOverviewPage,
  })
  const listRoute = createRoute({
    getParentRoute: () => adminRoute,
    path: '/events',
    component: EventsPage,
  })
  const layoutRoute = createRoute({
    getParentRoute: () => adminRoute,
    path: '/events/$eventId',
    component: EventLayout,
  })
  const indexRoute = createRoute({
    getParentRoute: () => layoutRoute,
    path: '/',
    component: EventIndexRedirect,
  })
  const overviewRoute = createRoute({
    getParentRoute: () => layoutRoute,
    path: '/overview',
    component: EventOverviewPage,
  })
  const targetsRoute = createRoute({
    getParentRoute: () => layoutRoute,
    path: '/targets',
    component: EventTargetsPage,
  })
  const teamsRoute = createRoute({
    getParentRoute: () => layoutRoute,
    path: '/teams',
    component: EventTeamsPage,
  })
  const stubRoute = (path: string, title: string) =>
    createRoute({
      getParentRoute: () => layoutRoute,
      path,
      component: () => <p>{title}</p>,
    })
  const router = createRouter({
    routeTree: rootRoute.addChildren([
      adminRoute.addChildren([
        platformRoute,
        listRoute,
        layoutRoute.addChildren([
          indexRoute,
          overviewRoute,
          targetsRoute,
          teamsRoute,
          stubRoute('/staff', 'Staff 页'),
          stubRoute('/ops', '运维台页'),
          stubRoute('/audit', '审计页'),
          stubRoute('/export', '导出页'),
          stubRoute('/settings', '设置页'),
        ]),
      ]),
    ]),
    history: createMemoryHistory({ initialEntries: ['/admin/events'] }),
    scrollRestoration: false,
  })
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })

  return {
    ...render(
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    ),
    router,
  }
}

async function selectRoster(csv: string) {
  const input = await screen.findByLabelText('导入队伍 CSV')
  const file = new File([csv], 'roster.csv', { type: 'text/csv' })
  fireEvent.change(input, { target: { files: [file] } })
  return file
}

describe('admin flow', () => {
  it('creates an event, runs preflight and imports teams with a credential download', async () => {
    const { fetchMock, backend } = stubBackend()
    backend.targets = [sampleTarget()]
    const download = mockDownload()

    const { router } = renderAdminFlow()

    // 1. 列表空态 → 打开创建表单 → 提交 → 进入赛事工作区概览。
    expect(await screen.findByText('还没有赛事。')).toBeInTheDocument()
    fireEvent.click(await screen.findByRole('button', { name: '新建赛事' }))
    fireEvent.change(screen.getByLabelText('赛事名称'), { target: { value: '集成赛' } })
    fireEvent.click(screen.getByRole('button', { name: '创建赛事' }))

    expect(await screen.findByRole('heading', { name: '集成赛' })).toBeInTheDocument()
    expect(screen.getByText(/赛事 #1/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: '题目·靶机' })).toBeInTheDocument()
    await waitFor(() => expect(router.state.location.pathname).toBe('/admin/events/1/overview'))
    expect(backend.createdPayloads).toHaveLength(1)
    expect(backend.createdPayloads[0]).toMatchObject({
      name: '集成赛',
      registration_mode: 'closed',
      round_duration_seconds: 300,
      rules: { attack_points: 50, defense_points: 30, max_team_size: 4 },
    })
    const createCall = fetchMock.mock.calls.find(
      ([input, init]) =>
        String(input) === '/api/admin/events' && init?.method === 'POST',
    )
    expect(createCall).toBeTruthy()

    // 2. 赛事头部“运行预检”展示逐项报告，不改变赛事状态。
    fireEvent.click(screen.getByRole('button', { name: '运行预检' }))

    expect(await screen.findByText('全部通过')).toBeInTheDocument()
    expect(screen.getByText('预检结果')).toBeInTheDocument()
    expect(screen.getByText('1/1 个靶机已启用')).toBeInTheDocument()
    expect(screen.getByText('2 支队伍')).toBeInTheDocument()
    expect(screen.getByText('草稿')).toBeInTheDocument()

    // 3. 题目·靶机页展示已配置的 builtin_http 靶机。
    fireEvent.click(screen.getByRole('link', { name: '题目·靶机' }))
    expect(await screen.findByText('nginx:1.27')).toBeInTheDocument()
    expect(screen.getByText('内置 HTTP')).toBeInTheDocument()

    // 4. 参赛队伍页导入 CSV → 凭据下载 → 列表刷新。
    fireEvent.click(screen.getByRole('link', { name: '参赛队伍' }))
    await selectRoster(rosterCsv)

    expect(await screen.findByText(/凭据文件已下载/)).toBeInTheDocument()
    expect(await screen.findByText('Blue Team')).toBeInTheDocument()
    expect(screen.getByText('Red Team')).toBeInTheDocument()

    const importCall = fetchMock.mock.calls.find(
      ([input, init]) =>
        String(input) === '/api/admin/events/1/teams/import' && init?.method === 'POST',
    )
    expect(importCall?.[1]?.body).toBe(rosterCsv)
    expect(new Headers(importCall?.[1]?.headers).get('Content-Type')).toBe('text/csv')

    expect(download.createObjectURL).toHaveBeenCalledTimes(1)
    const blob = download.createObjectURL.mock.calls[0]?.[0] as Blob
    expect(blob.type).toBe('text/csv;charset=utf-8')
    expect(await blob.text()).toBe(credentials)
    expect(download.click).toHaveBeenCalledTimes(1)
    const anchor = download.click.mock.instances[0] as HTMLAnchorElement
    expect(anchor.download).toBe('credentials.csv')
    expect(document.body.contains(anchor)).toBe(false)
    await waitFor(() =>
      expect(download.revokeObjectURL).toHaveBeenCalledWith('blob:credentials'),
    )
  })

  it('keeps the create form open and shows backend field errors', async () => {
    stubBackend()
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        if (String(input) === '/api/auth/me') {
          return jsonResponse({
            user: { id: 1, username: 'root', role: 'platform_admin' },
            csrf_token: 'csrf-token',
          })
        }
        if (String(input) === '/api/admin/events' && init?.method === 'POST') {
          return jsonResponse(
            {
              error: { code: 'invalid_event', message: '赛事参数不合法' },
              fields: [{ field: 'name', message: '名称不能为空' }],
            },
            400,
          )
        }
        return jsonResponse({ events: [] })
      }),
    )

    renderAdminFlow()

    expect(await screen.findByText('还没有赛事。')).toBeInTheDocument()
    fireEvent.click(await screen.findByRole('button', { name: '新建赛事' }))
    fireEvent.change(screen.getByLabelText('赛事名称'), { target: { value: 'x' } })
    fireEvent.click(screen.getByRole('button', { name: '创建赛事' }))

    expect(await screen.findByText('赛事参数不合法')).toBeInTheDocument()
    expect(screen.getByText('赛事名称：名称不能为空')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '创建赛事' })).toBeInTheDocument()
  })
})
