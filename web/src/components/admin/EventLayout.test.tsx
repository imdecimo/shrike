import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  Outlet,
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from '@tanstack/react-router'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { EventSettingsPage } from '@/pages/admin/EventSettingsPage'
import { EventLayout } from './EventLayout'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })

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

function eventPayload(overrides: Partial<typeof event> = {}) {
  return { ...event, ...overrides }
}

type Handler = (url: string, init?: RequestInit) => Response | undefined

function stubEventApi({
  eventBody = event,
  eventResponse,
  role = 'user',
  staffRole = 'admin',
  handler,
}: {
  eventBody?: typeof event
  eventResponse?: Response
  role?: string
  staffRole?: 'admin' | 'referee'
  handler?: Handler
} = {}) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    const handled = handler?.(url, init)
    if (handled) return handled
    if (url === '/api/auth/me') {
      return json({ user: { id: 9, username: 'judge', role }, csrf_token: 't' })
    }
    if (url === '/api/admin/events/7') {
      return eventResponse ?? json(eventBody)
    }
    if (url === '/api/admin/events/7/staff') {
      return json({ staff: [{ user_id: 9, username: 'judge', role: staffRole }] })
    }
    return new Response('not found', { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  return fetchMock
}

function renderEvent(path: string) {
  const rootRoute = createRootRoute({ component: Outlet })
  const listRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/admin/events',
    component: () => <p>赛事列表页</p>,
  })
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
  const settingsRoute = createRoute({
    getParentRoute: () => layoutRoute,
    path: '/settings',
    component: EventSettingsPage,
  })
  const router = createRouter({
    routeTree: rootRoute.addChildren([
      listRoute,
      layoutRoute.addChildren([overviewRoute, opsRoute, settingsRoute]),
    ]),
    history: createMemoryHistory({ initialEntries: [path] }),
    scrollRestoration: false,
  })
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return {
    ...render(
      <QueryClientProvider client={qc}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    ),
    router,
  }
}

function findCall(
  fetchMock: ReturnType<typeof stubEventApi>,
  url: string,
  method: string,
) {
  return fetchMock.mock.calls.find(
    ([input, init]) =>
      String(input) === url && (init?.method ?? 'GET').toUpperCase() === method,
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

  it('asks for confirmation before finishing from the event header', async () => {
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValue(false)
    const fetchMock = stubEventApi({
      handler: (url, init) =>
        url === '/api/admin/events/7/transition' && init?.method === 'POST'
          ? json(eventPayload({ status: 'finished' }))
          : undefined,
    })
    renderEvent('/admin/events/7/overview')

    fireEvent.click(await screen.findByRole('button', { name: '结束' }))

    expect(confirmSpy).toHaveBeenCalledTimes(1)
    expect(findCall(fetchMock, '/api/admin/events/7/transition', 'POST')).toBeUndefined()
  })

  it('finishes the event from the header once confirmed', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    const fetchMock = stubEventApi({
      handler: (url, init) =>
        url === '/api/admin/events/7/transition' && init?.method === 'POST'
          ? json(eventPayload({ status: 'finished' }))
          : undefined,
    })
    renderEvent('/admin/events/7/overview')

    fireEvent.click(await screen.findByRole('button', { name: '结束' }))

    await waitFor(() => {
      const call = findCall(fetchMock, '/api/admin/events/7/transition', 'POST')
      expect(JSON.parse(String(call?.[1]?.body))).toEqual({ action: 'finish' })
    })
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

  it('renders the draft lifecycle actions and delete for a platform admin', async () => {
    const fetchMock = stubEventApi({
      eventBody: eventPayload({ status: 'draft' }),
      role: 'platform_admin',
    })
    renderEvent('/admin/events/7/overview')

    expect(await screen.findByRole('heading', { name: 'E2E CTF' })).toBeInTheDocument()
    expect(screen.getByText('草稿')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: '← 返回赛事列表' })).toHaveAttribute(
      'href',
      '/admin/events',
    )
    expect(screen.getByRole('button', { name: '运行预检' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '运行预检并进入预检态' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '开放报名' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '归档' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '开始比赛' })).toBeNull()
    expect(screen.getByRole('button', { name: '删除赛事' })).toBeInTheDocument()
    // 平台管理员无需读取 Staff 列表即可判定删除权限。
    expect(fetchMock.mock.calls.map(([input]) => String(input))).not.toContain(
      '/api/admin/events/7/staff',
    )
  })

  it('hides delete from an event admin', async () => {
    stubEventApi({ eventBody: eventPayload({ status: 'draft' }) })
    renderEvent('/admin/events/7/overview')

    expect(await screen.findByRole('button', { name: '运行预检' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '删除赛事' })).toBeNull()
  })

  it('deletes the event after confirmation and returns to the list', async () => {
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValue(true)
    const fetchMock = stubEventApi({
      eventBody: eventPayload({ status: 'draft' }),
      role: 'platform_admin',
      handler: (url, init) =>
        url === '/api/admin/events/7' && init?.method === 'DELETE'
          ? new Response(null, { status: 204 })
          : undefined,
    })
    renderEvent('/admin/events/7/overview')

    fireEvent.click(await screen.findByRole('button', { name: '删除赛事' }))

    expect(confirmSpy).toHaveBeenCalledTimes(1)
    expect(await screen.findByText('赛事列表页')).toBeInTheDocument()
    expect(findCall(fetchMock, '/api/admin/events/7', 'DELETE')).toBeTruthy()
  })

  it('keeps the event when the deletion is cancelled', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(false)
    const fetchMock = stubEventApi({
      eventBody: eventPayload({ status: 'draft' }),
      role: 'platform_admin',
    })
    renderEvent('/admin/events/7/overview')

    fireEvent.click(await screen.findByRole('button', { name: '删除赛事' }))

    expect(findCall(fetchMock, '/api/admin/events/7', 'DELETE')).toBeUndefined()
    expect(screen.getByRole('heading', { name: 'E2E CTF' })).toBeInTheDocument()
  })

  it('renders the checks when a preflight transition fails', async () => {
    const fetchMock = stubEventApi({
      eventBody: eventPayload({ status: 'draft' }),
      role: 'platform_admin',
      handler: (url, init) =>
        url === '/api/admin/events/7/transition' && init?.method === 'POST'
          ? json(
              {
                error: { code: 'preflight_failed', message: '预检未通过，请修正后重试' },
                checks: [{ name: 'targets', ok: false, message: '至少需要一个启用的靶机' }],
              },
              400,
            )
          : undefined,
    })
    renderEvent('/admin/events/7/overview')

    fireEvent.click(await screen.findByRole('button', { name: '运行预检并进入预检态' }))

    expect(await screen.findByText('预检未通过，请修正后重试')).toBeInTheDocument()
    expect(screen.getByText('至少需要一个启用的靶机')).toBeInTheDocument()
    expect(screen.getByText('预检未通过')).toBeInTheDocument()

    const call = findCall(fetchMock, '/api/admin/events/7/transition', 'POST')
    expect(JSON.parse(String(call?.[1]?.body))).toEqual({ action: 'preflight' })
  })

  it('drops the previous preflight report when the event changes', async () => {
    stubEventApi({
      role: 'platform_admin',
      handler: (url, init) => {
        if (url === '/api/admin/events/8' && (init?.method ?? 'GET') === 'GET') {
          return json(eventPayload({ id: 8, name: '夏季赛' }))
        }
        if (url === '/api/admin/events/7/preflight' && init?.method === 'POST') {
          return json({ ok: true, checks: [{ name: 'event', ok: true, message: 'E2E CTF' }] })
        }
        return undefined
      },
    })
    const { router } = renderEvent('/admin/events/7/overview')

    fireEvent.click(await screen.findByRole('button', { name: '运行预检' }))
    expect(await screen.findByText('全部通过')).toBeInTheDocument()

    await act(async () => {
      await router.navigate({
        to: '/admin/events/$eventId/overview',
        params: { eventId: '8' },
      })
    })

    expect(await screen.findByRole('heading', { name: '夏季赛' })).toBeInTheDocument()
    expect(screen.queryByText('全部通过')).toBeNull()
  })

  it('locks the settings page for a non-draft event', async () => {
    stubEventApi({ role: 'platform_admin' })
    renderEvent('/admin/events/7/settings')

    expect(await screen.findByText(/设置已锁定/)).toBeInTheDocument()
    expect(screen.queryByLabelText('赛事名称')).toBeNull()
    expect(screen.queryByRole('button', { name: '删除赛事' })).toBeNull()
  })

  it('keeps the settings page read-only for a referee', async () => {
    stubEventApi({ eventBody: eventPayload({ status: 'draft' }), staffRole: 'referee' })
    renderEvent('/admin/events/7/settings')

    expect(await screen.findByText(/裁判无法修改赛事设置/)).toBeInTheDocument()
    expect(screen.queryByLabelText('赛事名称')).toBeNull()
    expect(screen.queryByRole('button', { name: '保存修改' })).toBeNull()
  })

  it('saves settings through PATCH and refetches the event header', async () => {
    let current = eventPayload({ status: 'draft' })
    const fetchMock = stubEventApi({
      role: 'platform_admin',
      handler: (url, init) => {
        const method = (init?.method ?? 'GET').toUpperCase()
        if (url === '/api/admin/events/7' && method === 'GET') {
          return json(current)
        }
        if (url === '/api/admin/events/7' && method === 'PATCH') {
          const body = JSON.parse(String(init?.body)) as { name: string }
          current = { ...current, name: body.name }
          return json(current)
        }
        return undefined
      },
    })
    renderEvent('/admin/events/7/settings')

    fireEvent.change(await screen.findByLabelText('赛事名称'), {
      target: { value: '春季联赛改' },
    })
    fireEvent.click(screen.getByRole('button', { name: '保存修改' }))

    expect(await screen.findByRole('heading', { name: '春季联赛改' })).toBeInTheDocument()

    const call = findCall(fetchMock, '/api/admin/events/7', 'PATCH')
    expect(JSON.parse(String(call?.[1]?.body))).toMatchObject({
      name: '春季联赛改',
      registration_mode: 'open_approval',
      round_duration_seconds: 120,
    })
  })
})
