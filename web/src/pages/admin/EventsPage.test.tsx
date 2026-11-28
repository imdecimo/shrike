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
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        jsonResponse({
          events: [
            sampleEvent(),
            sampleEvent({ id: 2, name: '夏季赛', status: 'running', registration_mode: 'closed' }),
          ],
        }),
      ),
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
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(jsonResponse({ events: [] })))

    renderEventsPage()

    expect(await screen.findByText('还没有赛事。')).toBeInTheDocument()
  })

  it('explains a 403 response', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        jsonResponse(
          { error: { code: 'forbidden', message: '需要平台管理员权限' } },
          403,
        ),
      ),
    )

    renderEventsPage()

    expect(
      await screen.findByText('需要平台管理员权限才能管理赛事。'),
    ).toBeInTheDocument()
  })

  it('shows backend field errors when creation is rejected', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      if (url === '/api/admin/events' && (init?.method ?? 'GET') === 'POST') {
        return jsonResponse(
          {
            error: { code: 'invalid_event', message: '赛事参数不合法' },
            fields: [{ field: 'name', message: '名称不能为空' }],
          },
          400,
        )
      }
      return jsonResponse({ events: [] })
    })
    vi.stubGlobal('fetch', fetchMock)

    renderEventsPage()

    expect(await screen.findByText('还没有赛事。')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '新建赛事' }))
    fireEvent.change(screen.getByLabelText('赛事名称'), { target: { value: 'x' } })
    fireEvent.click(screen.getByRole('button', { name: '创建赛事' }))

    expect(await screen.findByText('赛事参数不合法')).toBeInTheDocument()
    expect(screen.getByText('赛事名称：名称不能为空')).toBeInTheDocument()
  })

  it('creates an event, refetches the list and opens the detail page', async () => {
    const created = sampleEvent({ id: 7, name: '新建赛' })
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      if (url === '/api/admin/events' && (init?.method ?? 'GET') === 'POST') {
        return jsonResponse(created, 201)
      }
      if (url === '/api/admin/events') {
        return jsonResponse({ events: [] })
      }
      return new Response('not found', { status: 404 })
    })
    vi.stubGlobal('fetch', fetchMock)

    renderEventsPage()

    expect(await screen.findByText('还没有赛事。')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '新建赛事' }))
    fireEvent.change(screen.getByLabelText('赛事名称'), { target: { value: '新建赛' } })
    fireEvent.click(screen.getByRole('button', { name: '创建赛事' }))

    expect(await screen.findByText('赛事详情 7')).toBeInTheDocument()

    const postCall = fetchMock.mock.calls.find(([, init]) => init?.method === 'POST')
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

    const listCalls = fetchMock.mock.calls.filter(([, init]) => !init?.method)
    await waitFor(() => expect(listCalls.length).toBeGreaterThanOrEqual(2))
  })
})
