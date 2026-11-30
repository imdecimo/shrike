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
import { LoginPage } from './LoginPage'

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

function renderLoginPage() {
  const rootRoute = createRootRoute({ component: Outlet })
  const loginRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/login',
    component: LoginPage,
  })
  const adminRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/admin',
    component: () => <p>控制台</p>,
  })
  const playRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/play',
    component: () => <p>选手端</p>,
  })
  const router = createRouter({
    routeTree: rootRoute.addChildren([loginRoute, adminRoute, playRoute]),
    history: createMemoryHistory({ initialEntries: ['/login'] }),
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

describe('LoginPage', () => {
  it('links to the first-run setup page', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL) =>
        String(input) === '/api/auth/me'
          ? jsonResponse({ error: { code: 'unauthorized', message: '未登录' } }, 401)
          : new Response('not found', { status: 404 }),
      ),
    )

    renderLoginPage()

    const link = await screen.findByRole('link', { name: '首次部署？前往初始化' })
    expect(link).toHaveAttribute('href', '/setup')
  })

  it('sends the existing session CSRF token when logging in again', async () => {
    const me = {
      user: { id: 1, username: 'admin', role: 'platform_admin' },
      csrf_token: 'csrf-session',
    }
    const fetchMock = vi.fn(
      async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input)
        if (url === '/api/auth/me') return jsonResponse(me)
        if (url === '/api/auth/login') {
          expect(new Headers(init?.headers).get('X-CSRF-Token')).toBe('csrf-session')
          return jsonResponse(me)
        }
        return new Response('not found', { status: 404 })
      },
    )
    vi.stubGlobal('fetch', fetchMock)

    renderLoginPage()

    const submit = await screen.findByRole('button', { name: '登录' })
    await waitFor(() => expect(submit).not.toBeDisabled())
    fireEvent.change(screen.getByLabelText('用户名'), { target: { value: 'admin' } })
    fireEvent.change(screen.getByLabelText('密码'), { target: { value: 'password-123' } })
    fireEvent.click(submit)

    expect(await screen.findByText('控制台')).toBeInTheDocument()
    expect(
      fetchMock.mock.calls.some(([input, init]) => {
        if (String(input) !== '/api/auth/login') return false
        return new Headers(init?.headers).get('X-CSRF-Token') === 'csrf-session'
      }),
    ).toBe(true)
  })

  it('sends players to the play area after login', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input)
      if (url === '/api/auth/me') {
        return jsonResponse({ error: { code: 'unauthorized', message: '未登录' } }, 401)
      }
      if (url === '/api/auth/login') {
        return jsonResponse({ user: { id: 2, username: 'player', role: 'player' } })
      }
      return new Response('not found', { status: 404 })
    })
    vi.stubGlobal('fetch', fetchMock)

    renderLoginPage()

    const submit = await screen.findByRole('button', { name: '登录' })
    await waitFor(() => expect(submit).not.toBeDisabled())
    fireEvent.change(screen.getByLabelText('用户名'), { target: { value: 'player' } })
    fireEvent.change(screen.getByLabelText('密码'), { target: { value: 'password-123' } })
    fireEvent.click(submit)

    expect(await screen.findByText('选手端')).toBeInTheDocument()
  })
})
