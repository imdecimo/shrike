import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  Outlet,
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from '@tanstack/react-router'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Event, Target, Team } from '@/lib/types'
import { EventDetailPage } from './EventDetailPage'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

function sampleEvent(overrides: Partial<Event> = {}): Event {
  return {
    id: 1,
    name: '春季联赛',
    description: '校内练习赛',
    status: 'draft',
    registration_mode: 'invite',
    start_at: '2026-12-01T02:00:00Z',
    end_at: '2026-12-01T10:00:00Z',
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
    internal_port: 8080,
    env: {},
    flag_delivery: 'file',
    flag_file_path: '/flag',
    checker_type: 'script',
    checker_path: 'web/check.sh',
    checker_config: {},
    cpu_limit: 0.5,
    memory_mb: 256,
    pids_limit: 128,
    attack_points: 50,
    defense_points: null,
    enabled: true,
    order_index: 0,
    created_at: '2026-11-01T00:00:00Z',
    updated_at: '2026-11-01T00:00:00Z',
    ...overrides,
  }
}

function sampleTeam(overrides: Partial<Team> = {}): Team {
  return {
    id: 5,
    event_id: 1,
    name: 'Alpha',
    affiliation: '计算机学院',
    invite_code: 'invite-alpha',
    status: 'pending',
    member_count: 3,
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

const platformAdminMe = {
  user: { id: 1, username: 'root', role: 'platform_admin' },
  csrf_token: 'csrf-token',
}

function stubFetch(handler: Handler) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    const handled = handler(url, init)
    if (handled) return handled
    // 默认登录身份为平台管理员；角色相关用例在 handler 中覆写 /auth/me 与 /staff。
    if (url === '/api/auth/me') return jsonResponse(platformAdminMe)
    if (url === '/api/admin/events/1/staff') return jsonResponse({ staff: [] })
    return new Response('not found', { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  return fetchMock
}

function eventAdminMe() {
  return {
    user: { id: 9, username: 'judge', role: 'user' },
    csrf_token: 'csrf-token',
  }
}

function staffResponse(role: 'admin' | 'referee') {
  return jsonResponse({ staff: [{ user_id: 9, username: 'judge', role }] })
}

function renderDetailPage() {
  const rootRoute = createRootRoute({ component: Outlet })
  const listRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/admin/events',
    component: () => <p>赛事列表页</p>,
  })
  const detailRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/admin/events/$eventId',
    component: EventDetailPage,
  })
  const router = createRouter({
    routeTree: rootRoute.addChildren([listRoute, detailRoute]),
    history: createMemoryHistory({ initialEntries: ['/admin/events/1'] }),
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

function calledWith(fetchMock: ReturnType<typeof stubFetch>, url: string, method: string) {
  return fetchMock.mock.calls.find(
    ([input, init]) =>
      String(input) === url && (init?.method ?? 'GET').toUpperCase() === method,
  )
}

describe('EventDetailPage', () => {
  it('renders a draft event with its lifecycle actions and editable settings', async () => {
    stubFetch((url) => (url === '/api/admin/events/1' ? jsonResponse(sampleEvent()) : undefined))

    renderDetailPage()

    expect(await screen.findByRole('heading', { name: '春季联赛' })).toBeInTheDocument()
    expect(screen.getByText('草稿')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: '← 返回赛事列表' })).toHaveAttribute(
      'href',
      '/admin/events',
    )
    expect(screen.getByRole('button', { name: '运行预检' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '运行预检并进入预检态' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '开放报名' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '归档' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '开始比赛' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: '删除赛事' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '导出成绩' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '导出提交' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '导出审计' })).toBeInTheDocument()
    expect(await screen.findByLabelText('赛事名称')).toHaveValue('春季联赛')
  })

  it('locks settings and hides delete for a running event', async () => {
    stubFetch((url) =>
      url === '/api/admin/events/1'
        ? jsonResponse(sampleEvent({ status: 'running' }))
        : undefined,
    )

    renderDetailPage()

    expect(await screen.findByRole('heading', { name: '春季联赛' })).toBeInTheDocument()
    expect(screen.getByText('进行中')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '暂停' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '结束' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '删除赛事' })).not.toBeInTheDocument()
    expect(screen.queryByLabelText('赛事名称')).not.toBeInTheDocument()
    expect(screen.getByText(/设置已锁定/)).toBeInTheDocument()
  })

  it('renders the checks when a preflight transition fails', async () => {
    const fetchMock = stubFetch((url, init) => {
      if (url === '/api/admin/events/1' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse(sampleEvent())
      }
      if (url === '/api/admin/events/1/transition' && init?.method === 'POST') {
        return jsonResponse(
          {
            error: { code: 'preflight_failed', message: '预检未通过，请修正后重试' },
            checks: [{ name: 'targets', ok: false, message: '至少需要一个启用的靶机' }],
          },
          400,
        )
      }
      return undefined
    })

    renderDetailPage()

    fireEvent.click(await screen.findByRole('button', { name: '运行预检并进入预检态' }))

    expect(await screen.findByText('预检未通过，请修正后重试')).toBeInTheDocument()
    expect(screen.getByText('至少需要一个启用的靶机')).toBeInTheDocument()
    expect(screen.getByText('预检未通过')).toBeInTheDocument()

    const call = calledWith(fetchMock, '/api/admin/events/1/transition', 'POST')
    expect(JSON.parse(String(call?.[1]?.body))).toEqual({ action: 'preflight' })
  })

  it('shows a preflight report without changing status', async () => {
    const fetchMock = stubFetch((url, init) => {
      if (url === '/api/admin/events/1' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse(sampleEvent())
      }
      if (url === '/api/admin/events/1/preflight' && init?.method === 'POST') {
        return jsonResponse({
          ok: true,
          checks: [{ name: 'event', ok: true, message: '春季联赛' }],
        })
      }
      return undefined
    })

    renderDetailPage()

    fireEvent.click(await screen.findByRole('button', { name: '运行预检' }))

    expect(await screen.findByText('全部通过')).toBeInTheDocument()
    expect(screen.getByText('预检结果')).toBeInTheDocument()
    expect(screen.getByText('草稿')).toBeInTheDocument()
    expect(calledWith(fetchMock, '/api/admin/events/1/transition', 'POST')).toBeUndefined()
  })

  it('saves settings through PATCH and refetches the event', async () => {
    let current = sampleEvent()
    const fetchMock = stubFetch((url, init) => {
      if (url === '/api/admin/events/1' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse(current)
      }
      if (url === '/api/admin/events/1' && init?.method === 'PATCH') {
        const body = JSON.parse(String(init.body)) as { name: string }
        current = { ...current, name: body.name }
        return jsonResponse(current)
      }
      return undefined
    })

    renderDetailPage()

    await screen.findByRole('heading', { name: '春季联赛' })
    fireEvent.change(await screen.findByLabelText('赛事名称'), {
      target: { value: '春季联赛改' },
    })
    fireEvent.click(screen.getByRole('button', { name: '保存修改' }))

    expect(await screen.findByRole('heading', { name: '春季联赛改' })).toBeInTheDocument()

    const call = calledWith(fetchMock, '/api/admin/events/1', 'PATCH')
    expect(JSON.parse(String(call?.[1]?.body))).toMatchObject({
      name: '春季联赛改',
      registration_mode: 'invite',
      round_duration_seconds: 300,
      rules: { attack_points: 50, defense_points: 30, max_team_size: 4 },
    })
  })

  it('deletes after confirmation and returns to the list', async () => {
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValue(true)
    const fetchMock = stubFetch((url, init) => {
      if (url === '/api/admin/events/1' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse(sampleEvent())
      }
      if (url === '/api/admin/events/1' && init?.method === 'DELETE') {
        return new Response(null, { status: 204 })
      }
      return undefined
    })

    renderDetailPage()

    fireEvent.click(await screen.findByRole('button', { name: '删除赛事' }))

    expect(confirmSpy).toHaveBeenCalledTimes(1)
    expect(await screen.findByText('赛事列表页')).toBeInTheDocument()
    expect(calledWith(fetchMock, '/api/admin/events/1', 'DELETE')).toBeTruthy()
  })

  it('does not delete when confirmation is cancelled', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(false)
    const fetchMock = stubFetch((url) =>
      url === '/api/admin/events/1' ? jsonResponse(sampleEvent()) : undefined,
    )

    renderDetailPage()

    fireEvent.click(await screen.findByRole('button', { name: '删除赛事' }))

    expect(calledWith(fetchMock, '/api/admin/events/1', 'DELETE')).toBeUndefined()
    expect(screen.getByRole('heading', { name: '春季联赛' })).toBeInTheDocument()
  })

  it('hides every write control for a referee', async () => {
    stubFetch((url, init) => {
      if (url === '/api/auth/me') return jsonResponse(eventAdminMe())
      if (url === '/api/admin/events/1/staff') return staffResponse('referee')
      if (url === '/api/admin/events/1' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse(sampleEvent())
      }
      if (url === '/api/admin/events/1/targets' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse({ targets: [sampleTarget()] })
      }
      if (url === '/api/admin/events/1/teams' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse({ teams: [sampleTeam()] })
      }
      return undefined
    })

    renderDetailPage()

    expect(
      await screen.findByText(/当前为配置只读视图：裁判不能修改赛事设置或靶机/),
    ).toBeInTheDocument()
    expect(await screen.findByText(/裁判无法修改赛事设置/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '运行预检' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '运行预检并进入预检态' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '开放报名' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '归档' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '删除赛事' })).not.toBeInTheDocument()
    expect(screen.queryByLabelText('赛事名称')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('tab', { name: '靶机' }))
    expect(await screen.findByText('nginx:1.27')).toBeInTheDocument()
    expect(screen.getByText(/裁判无法新增、编辑或删除靶机/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '添加靶机' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '编辑' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '删除' })).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('tab', { name: '队伍' }))
    expect(await screen.findByText('Alpha')).toBeInTheDocument()
    expect(screen.getByText(/裁判可以查看队伍名单/)).toBeInTheDocument()
    expect(screen.queryByLabelText('导入队伍 CSV')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '通过' })).not.toBeInTheDocument()
  })

  it('lets an event admin manage lifecycle and settings but not delete', async () => {
    stubFetch((url, init) => {
      if (url === '/api/auth/me') return jsonResponse(eventAdminMe())
      if (url === '/api/admin/events/1/staff') return staffResponse('admin')
      if (url === '/api/admin/events/1' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse(sampleEvent())
      }
      return undefined
    })

    renderDetailPage()

    expect(await screen.findByRole('button', { name: '运行预检' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '运行预检并进入预检态' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '开放报名' })).toBeInTheDocument()
    expect(await screen.findByLabelText('赛事名称')).toHaveValue('春季联赛')
    expect(screen.getByRole('button', { name: '保存修改' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '删除赛事' })).not.toBeInTheDocument()
    expect(screen.queryByText(/当前为配置只读视图/)).not.toBeInTheDocument()
  })

  it('shows delete for a platform admin without loading the staff list', async () => {
    const fetchMock = stubFetch((url) =>
      url === '/api/admin/events/1'
        ? jsonResponse(sampleEvent({ status: 'archived' }))
        : undefined,
    )

    renderDetailPage()

    expect(await screen.findByRole('button', { name: '删除赛事' })).toBeInTheDocument()
    expect(calledWith(fetchMock, '/api/admin/events/1/staff', 'GET')).toBeUndefined()
  })

  it('drops the previous preflight report when the event changes', async () => {
    stubFetch((url, init) => {
      if (url === '/api/admin/events/1' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse(sampleEvent())
      }
      if (url === '/api/admin/events/2' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse(sampleEvent({ id: 2, name: '夏季赛' }))
      }
      if (url === '/api/admin/events/1/preflight' && init?.method === 'POST') {
        return jsonResponse({
          ok: true,
          checks: [{ name: 'event', ok: true, message: '春季联赛' }],
        })
      }
      return undefined
    })

    const { router } = renderDetailPage()

    fireEvent.click(await screen.findByRole('button', { name: '运行预检' }))
    expect(await screen.findByText('全部通过')).toBeInTheDocument()

    await act(async () => {
      await router.navigate({
        to: '/admin/events/$eventId',
        params: { eventId: '2' },
      })
    })

    expect(await screen.findByRole('heading', { name: '夏季赛' })).toBeInTheDocument()
    expect(screen.queryByText('全部通过')).not.toBeInTheDocument()
  })

  it('mounts the targets panel on the targets tab', async () => {
    stubFetch((url, init) => {
      if (url === '/api/admin/events/1' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse(sampleEvent())
      }
      if (url === '/api/admin/events/1/targets' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse({ targets: [sampleTarget()] })
      }
      return undefined
    })

    renderDetailPage()

    fireEvent.click(await screen.findByRole('tab', { name: '靶机' }))

    expect(await screen.findByText('nginx:1.27')).toBeInTheDocument()
    expect(screen.getByText('web/check.sh')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '添加靶机' })).toBeInTheDocument()
  })

  it('mounts the teams panel on the teams tab', async () => {
    stubFetch((url, init) => {
      if (url === '/api/admin/events/1' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse(sampleEvent({ status: 'registration' }))
      }
      if (url === '/api/admin/events/1/teams' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse({ teams: [sampleTeam()] })
      }
      return undefined
    })

    renderDetailPage()

    fireEvent.click(await screen.findByRole('tab', { name: '队伍' }))

    expect(await screen.findByText('Alpha')).toBeInTheDocument()
    expect(screen.getByText('invite-alpha')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '通过' })).toBeInTheDocument()
    expect(screen.getByLabelText('导入队伍 CSV')).toBeInTheDocument()
  })

  it('mounts the staff panel on the staff tab', async () => {
    stubFetch((url, init) => {
      if (url === '/api/auth/me') {
        return jsonResponse({
          user: { id: 1, username: 'root', role: 'platform_admin' },
          csrf_token: 'csrf-token',
        })
      }
      if (url === '/api/admin/events/1' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse(sampleEvent())
      }
      if (url === '/api/admin/events/1/staff' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse({
          staff: [{ user_id: 9, username: 'judge', role: 'referee' }],
        })
      }
      return undefined
    })

    renderDetailPage()

    fireEvent.click(await screen.findByRole('tab', { name: 'Staff' }))

    expect(await screen.findByText('judge')).toBeInTheDocument()
    expect(screen.getByLabelText('用户名')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '添加 Staff' })).toBeInTheDocument()
  })

  it('explains a missing event', async () => {
    stubFetch((url) =>
      url === '/api/admin/events/1'
        ? jsonResponse(
            { error: { code: 'event_not_found', message: '赛事不存在' } },
            404,
          )
        : undefined,
    )

    renderDetailPage()

    expect(await screen.findByRole('heading', { name: '赛事不存在' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: '← 返回赛事列表' })).toBeInTheDocument()
  })

  it('explains a forbidden event', async () => {
    stubFetch((url) =>
      url === '/api/admin/events/1'
        ? jsonResponse({ error: { code: 'forbidden', message: '无权限' } }, 403)
        : undefined,
    )

    renderDetailPage()

    expect(await screen.findByRole('heading', { name: '无权访问' })).toBeInTheDocument()
    expect(screen.getByText(/没有权限管理该赛事/)).toBeInTheDocument()
  })
})
