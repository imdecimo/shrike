import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  Outlet,
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from '@tanstack/react-router'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { EventLayout } from './EventLayout'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const json = (body: unknown) =>
  new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })

const event = {
  id: 7,
  name: 'E2E CTF',
  description: '',
  status: 'running',
  registration_mode: 'open_approval',
  start_at: null,
  end_at: null,
  round_duration_seconds: 120,
  flag_format: 'flag',
  public_scoreboard: true,
  rules: {
    attack_points: 50, defense_points: 30, down_penalty: 0, attack_mode: 'fixed',
    checker_retries: 2, checker_grace_seconds: 30, show_own_flag: true,
    self_reset: 'off', max_team_size: 4, teardown_delay_seconds: 600,
  },
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
}

function stubEventApi({
  eventResponse,
  role = 'user',
  staffRole = 'admin',
}: {
  eventResponse?: Response
  role?: string
  staffRole?: 'admin' | 'referee'
}) {
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input)
      if (url === '/api/auth/me') {
        return json({ user: { id: 9, username: 'judge', role }, csrf_token: 't' })
      }
      if (url === '/api/admin/events/7') {
        return eventResponse ?? json(event)
      }
      if (url === '/api/admin/events/7/staff') {
        return json({ staff: [{ user_id: 9, username: 'judge', role: staffRole }] })
      }
      return new Response('not found', { status: 404 })
    }),
  )
}

function renderEvent(path: string) {
  const rootRoute = createRootRoute({ component: Outlet })
  const layoutRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/admin/events/$eventId',
    component: EventLayout,
  })
  const overviewRoute = createRoute({
    getParentRoute: () => layoutRoute,
    path: '/overview',
    component: () => <p>概览内容</p>,
  })
  const opsRoute = createRoute({
    getParentRoute: () => layoutRoute,
    path: '/ops',
    component: () => <p>运维内容</p>,
  })
  const router = createRouter({
    routeTree: rootRoute.addChildren([
      layoutRoute.addChildren([overviewRoute, opsRoute]),
    ]),
    history: createMemoryHistory({ initialEntries: [path] }),
    scrollRestoration: false,
  })
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
}

const workspaceLabels = ['概览', '题目·靶机', '参赛队伍', 'Staff', '运维台', '审计', '导出', '设置']

describe('EventLayout', () => {
  it('renders the event header and all workspace links', async () => {
    stubEventApi({})
    renderEvent('/admin/events/7/overview')
    expect(await screen.findByText('E2E CTF')).toBeInTheDocument()
    expect(await screen.findByText('概览内容')).toBeInTheDocument()
    for (const label of workspaceLabels) {
      expect(screen.getByRole('link', { name: label })).toBeInTheDocument()
    }
    expect(screen.getByRole('link', { name: '运维台' })).toHaveAttribute(
      'href',
      '/admin/events/7/ops',
    )
  })

  it('shows the lifecycle actions for an event admin', async () => {
    stubEventApi({ role: 'user' })
    renderEvent('/admin/events/7/overview')
    expect(await screen.findByRole('button', { name: '暂停' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '结束' })).toBeInTheDocument()
    expect(screen.queryByText(/当前为配置只读视图/)).toBeNull()
  })

  it('hides lifecycle writes and shows the read-only notice for a referee', async () => {
    stubEventApi({ staffRole: 'referee' })
    renderEvent('/admin/events/7/overview')
    expect(await screen.findByText(/当前为配置只读视图/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '暂停' })).toBeNull()
    expect(screen.queryByRole('button', { name: '运行预检' })).toBeNull()
  })

  it('reports a missing event', async () => {
    stubEventApi({
      eventResponse: new Response(JSON.stringify({ error: { code: 'not_found', message: '赛事不存在' } }), {
        status: 404,
        headers: { 'Content-Type': 'application/json' },
      }),
    })
    renderEvent('/admin/events/7/overview')
    expect(await screen.findByRole('heading', { name: '赛事不存在' })).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: '运维台' })).toBeNull()
  })

  it('reports an event the account cannot manage', async () => {
    stubEventApi({
      eventResponse: new Response(JSON.stringify({ error: { code: 'forbidden', message: '无权访问' } }), {
        status: 403,
        headers: { 'Content-Type': 'application/json' },
      }),
    })
    renderEvent('/admin/events/7/overview')
    expect(await screen.findByRole('heading', { name: '无权访问' })).toBeInTheDocument()
  })
})
