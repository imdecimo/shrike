import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  Outlet,
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from '@tanstack/react-router'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Event } from '@/lib/types'
import { EventsPage } from './EventsPage'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

function sampleEvent(overrides: Partial<Event> = {}): Event {
  return {
    id: 1,
    name: '春季联赛',
    description: '',
    status: 'draft',
    registration_mode: 'invite',
    start_at: '2026-12-01T02:00:00Z',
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

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

type Handler = (url: string, init?: RequestInit) => Response | undefined

function meResponse(role: 'platform_admin' | 'user') {
  return jsonResponse({
    user: { id: role === 'platform_admin' ? 1 : 9, username: 'user', role },
    csrf_token: 'csrf-token',
  })
}

function stubFetch(handler: Handler, role: 'platform_admin' | 'user' = 'platform_admin') {
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    if (url === '/api/auth/me') return handler(url, init) ?? meResponse(role)
    return handler(url, init) ?? new Response('not found', { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  return fetchMock
}

function renderEventsPage() {
  function DetailStub() {
    const { eventId } = detailRoute.useParams()
    return <p>赛事详情 {eventId}</p>
  }

  const rootRoute = createRootRoute({ component: Outlet })
  const listRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/admin/events',
    component: EventsPage,
  })
  const detailRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/admin/events/$eventId',
    component: DetailStub,
  })
  const router = createRouter({
    routeTree: rootRoute.addChildren([listRoute, detailRoute]),
    history: createMemoryHistory({ initialEntries: ['/admin/events'] }),
    scrollRestoration: false,
  })
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })

  return render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
}

describe('EventsPage', () => {
  it('lists events with status, registration mode and a detail link', async () => {
    stubFetch((url) =>
      url === '/api/admin/events'
        ? jsonResponse({
            events: [
              sampleEvent(),
              sampleEvent({
                id: 2,
                name: '夏季赛',
                status: 'running',
                registration_mode: 'closed',
              }),
            ],
          })
        : undefined,
    )

    renderEventsPage()

    expect(await screen.findByText('春季联赛')).toBeInTheDocument()
    expect(screen.getByText('夏季赛')).toBeInTheDocument()
    expect(screen.getByText('草稿')).toBeInTheDocument()
    expect(screen.getByText('进行中')).toBeInTheDocument()
    expect(screen.getByText('邀请制')).toBeInTheDocument()
    expect(screen.getByText('关闭报名')).toBeInTheDocument()
    expect(screen.getAllByRole('link', { name: '查看' })[0]).toHaveAttribute(
      'href',
      '/admin/events/1',
    )
  })

  it('shows an empty state when there are no events', async () => {
    stubFetch((url) =>
      url === '/api/admin/events' ? jsonResponse({ events: [] }) : undefined,
    )

    renderEventsPage()

    expect(await screen.findByText('还没有赛事。')).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: '新建赛事' })).toBeInTheDocument()
  })

  it('explains a 403 response', async () => {
    stubFetch((url) =>
      url === '/api/admin/events'
        ? jsonResponse({ error: { code: 'forbidden', message: '需要平台管理员权限' } }, 403)
        : undefined,
    )

    renderEventsPage()

    expect(
      await screen.findByText('需要平台管理员权限才能管理赛事。'),
    ).toBeInTheDocument()
  })

  it('shows backend field errors when creation is rejected', async () => {
    stubFetch((url, init) => {
      if (url === '/api/admin/events' && (init?.method ?? 'GET') === 'POST') {
        return jsonResponse(
          {
            error: { code: 'invalid_event', message: '赛事参数不合法' },
            fields: [{ field: 'name', message: '名称不能为空' }],
          },
          400,
        )
      }
      if (url === '/api/admin/events') return jsonResponse({ events: [] })
      return undefined
    })

    renderEventsPage()

    expect(await screen.findByText('还没有赛事。')).toBeInTheDocument()
    fireEvent.click(await screen.findByRole('button', { name: '新建赛事' }))
    fireEvent.change(screen.getByLabelText('赛事名称'), { target: { value: 'x' } })
    fireEvent.click(screen.getByRole('button', { name: '创建赛事' }))

    expect(await screen.findByText('赛事参数不合法')).toBeInTheDocument()
    expect(screen.getByText('赛事名称：名称不能为空')).toBeInTheDocument()
  })

  it('creates an event, refetches the list and opens the detail page', async () => {
    const created = sampleEvent({ id: 7, name: '新建赛' })
    const fetchMock = stubFetch((url, init) => {
      if (url === '/api/admin/events' && (init?.method ?? 'GET') === 'POST') {
        return jsonResponse(created, 201)
      }
      if (url === '/api/admin/events') {
        return jsonResponse({ events: [] })
      }
      return undefined
    })

    renderEventsPage()

    expect(await screen.findByText('还没有赛事。')).toBeInTheDocument()
    fireEvent.click(await screen.findByRole('button', { name: '新建赛事' }))
    fireEvent.change(screen.getByLabelText('赛事名称'), { target: { value: '新建赛' } })
    fireEvent.click(screen.getByRole('button', { name: '创建赛事' }))

    expect(await screen.findByText('赛事详情 7')).toBeInTheDocument()

    const calls = fetchMock.mock.calls
    const postCall = calls.find(([, init]) => init?.method === 'POST')
    expect(postCall).toBeTruthy()
    const body = JSON.parse(String(postCall?.[1]?.body)) as Record<string, unknown>
    expect(body).toMatchObject({
      name: '新建赛',
      registration_mode: 'closed',
      start_at: '',
      end_at: '',
      round_duration_seconds: 300,
      rules: { attack_points: 50, defense_points: 30, max_team_size: 4 },
      flag_format: 'flag',
      public_scoreboard: true,
    })

    const listCalls = calls.filter(
      ([input, init]) => String(input) === '/api/admin/events' && !init?.method,
    )
    await waitFor(() => expect(listCalls.length).toBeGreaterThanOrEqual(2))
  })

  it('hides event creation for a non-platform admin and explains the read-only list', async () => {
    stubFetch(
      (url) =>
        url === '/api/admin/events' ? jsonResponse({ events: [sampleEvent()] }) : undefined,
      'user',
    )

    renderEventsPage()

    expect(await screen.findByText('春季联赛')).toBeInTheDocument()
    expect(
      await screen.findByText(/只有平台管理员可以新建或删除赛事/),
    ).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '新建赛事' })).not.toBeInTheDocument()
    expect(screen.getAllByRole('link', { name: '查看' })[0]).toHaveAttribute(
      'href',
      '/admin/events/1',
    )
  })
})
