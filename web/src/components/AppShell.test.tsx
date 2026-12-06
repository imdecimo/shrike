import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from '@tanstack/react-router'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { Root } from './AppShell'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

type ShellFetchOptions = {
  me?: { id: number; username: string; role: string; avatar_url?: string | null }
  events?: unknown[]
  unauthorized?: boolean
}

function stubShellFetch({ me, events = [], unauthorized = false }: ShellFetchOptions) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL, _init?: RequestInit) => {
    const url = String(input)
    if (url === '/api/auth/me') {
      if (unauthorized || !me) {
        return jsonResponse({ error: { code: 'unauthorized', message: '未登录' } }, 401)
      }
      return jsonResponse({ user: me, csrf_token: 'csrf-session' })
    }
    if (url === '/api/admin/events') return jsonResponse({ events })
    if (url === '/api/auth/logout') return jsonResponse({ status: 'ok' })
    return new Response('not found', { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  return fetchMock
}

function renderShell(initial = '/') {
  const rootRoute = createRootRoute({ component: Root })
  const page = (label: string) => () => <p>{label}</p>
  const router = createRouter({
    routeTree: rootRoute.addChildren([
      createRoute({ getParentRoute: () => rootRoute, path: '/', component: page('首页') }),
      createRoute({ getParentRoute: () => rootRoute, path: '/login', component: page('登录页') }),
      createRoute({ getParentRoute: () => rootRoute, path: '/play', component: page('选手页') }),
      createRoute({ getParentRoute: () => rootRoute, path: '/admin', component: page('平台页') }),
      createRoute({ getParentRoute: () => rootRoute, path: '/screen', component: page('大屏页') }),
      createRoute({ getParentRoute: () => rootRoute, path: '/account/profile', component: page('账号设置页') }),
    ]),
    history: createMemoryHistory({ initialEntries: [initial] }),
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
    queryClient,
  }
}

describe('AppShell', () => {
  it('shows the current user and logs out with the session CSRF token', async () => {
    const fetchMock = stubShellFetch({
      me: { id: 1, username: 'decimo', role: 'platform_admin' },
    })

    renderShell()

    expect(await screen.findByText('decimo')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '退出登录' }))

    expect(await screen.findByText('登录页')).toBeInTheDocument()
    const logoutCall = fetchMock.mock.calls.find(([input]) => String(input) === '/api/auth/logout')
    expect(logoutCall).toBeTruthy()
    const init = logoutCall![1] as RequestInit
    expect(init.method).toBe('POST')
    expect(new Headers(init.headers).get('X-CSRF-Token')).toBe('csrf-session')
  })

  it('links the avatar and username to the profile page', async () => {
    stubShellFetch({
      me: { id: 4, username: 'alice', role: 'user', avatar_url: '/uploads/avatars/a.png' },
    })

    renderShell()

    const link = await screen.findByRole('link', { name: /alice/ })
    expect(link).toHaveAttribute('href', '/account/profile')
    expect(screen.getByRole('img', { name: 'alice 的头像' })).toHaveAttribute(
      'src',
      '/uploads/avatars/a.png',
    )
  })

  it('shows a login link when there is no session', async () => {
    stubShellFetch({ unauthorized: true })

    renderShell()

    const link = await screen.findByRole('link', { name: '登录' })
    expect(link).toHaveAttribute('href', '/login')
  })

  it('hides the admin link from players', async () => {
    const fetchMock = stubShellFetch({
      me: { id: 2, username: 'alice', role: 'user' },
      events: [],
    })

    const { queryClient } = renderShell()

    expect(await screen.findByText('alice')).toBeInTheDocument()
    await waitFor(() =>
      expect(fetchMock).toHaveBeenCalledWith('/api/admin/events', expect.anything()),
    )
    // 等探测查询真正落到空列表，避免在请求返回前就断言「没有管理」。
    await waitFor(() =>
      expect(queryClient.getQueryState(['admin-events'])?.status).toBe('success'),
    )
    expect(queryClient.getQueryData(['admin-events'])).toEqual({ events: [] })
    expect(screen.queryByRole('link', { name: '管理' })).toBeNull()
  })

  it('drops the cached event list on logout', async () => {
    stubShellFetch({
      me: { id: 3, username: 'judge', role: 'user' },
      events: [{ id: 7 }],
    })

    const { queryClient } = renderShell()

    expect(await screen.findByRole('link', { name: '管理' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '退出登录' }))
    expect(await screen.findByText('登录页')).toBeInTheDocument()
    expect(queryClient.getQueryData(['admin-events'])).toBeUndefined()
    expect(screen.queryByRole('link', { name: '管理' })).toBeNull()
  })

  it('shows the admin link to a platform admin', async () => {
    stubShellFetch({ me: { id: 1, username: 'decimo', role: 'platform_admin' } })

    renderShell()

    expect(await screen.findByRole('link', { name: '管理' })).toHaveAttribute('href', '/admin')
    expect(screen.queryByRole('link', { name: '选手视图' })).toBeNull()
  })

  it('shows the admin link to event staff', async () => {
    stubShellFetch({
      me: { id: 3, username: 'judge', role: 'user' },
      events: [{ id: 7 }],
    })

    renderShell()

    expect(await screen.findByRole('link', { name: '管理' })).toHaveAttribute('href', '/admin')
  })

  it('shows only the player view link inside the admin area', async () => {
    stubShellFetch({
      me: { id: 3, username: 'judge', role: 'user' },
      events: [{ id: 7 }],
    })

    renderShell('/admin')

    expect(await screen.findByText('平台页')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: '选手视图' })).toHaveAttribute('href', '/play')
    expect(screen.queryByRole('link', { name: '管理' })).toBeNull()
    expect(screen.queryByRole('link', { name: '我的队伍' })).toBeNull()
  })

  it('renders only the screen page under /screen', async () => {
    stubShellFetch({ me: { id: 1, username: 'decimo', role: 'platform_admin' } })

    renderShell('/screen')

    expect(await screen.findByText('大屏页')).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Shrike' })).toBeNull()
    expect(screen.queryByRole('button', { name: '退出登录' })).toBeNull()
    expect(screen.queryByRole('link', { name: '管理' })).toBeNull()
  })
})
