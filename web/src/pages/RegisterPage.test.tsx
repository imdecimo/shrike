import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  Outlet,
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from '@tanstack/react-router'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { RegisterPage } from './RegisterPage'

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

function renderRegisterPage() {
  const rootRoute = createRootRoute({ component: Outlet })
  const registerRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/register',
    component: RegisterPage,
  })
  const loginRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/login',
    component: () => <p>登录</p>,
  })
  const homeRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/',
    component: () => <p>首页</p>,
  })
  const router = createRouter({
    routeTree: rootRoute.addChildren([registerRoute, loginRoute, homeRoute]),
    history: createMemoryHistory({ initialEntries: ['/register'] }),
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

async function fillForm(username: string, password: string, confirm: string) {
  fireEvent.change(await screen.findByLabelText('用户名'), { target: { value: username } })
  fireEvent.change(await screen.findByLabelText('密码'), { target: { value: password } })
  fireEvent.change(await screen.findByLabelText('确认密码'), { target: { value: confirm } })
  fireEvent.click(screen.getByRole('button', { name: '注册' }))
}

describe('RegisterPage', () => {
  it('registers, logs in and lands on the home redirect', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input)
      if (url === '/api/auth/register') return jsonResponse({ user: { id: 2, username: 'player1' } }, 201)
      if (url === '/api/auth/login') return jsonResponse({ user: { id: 2, username: 'player1' }, csrf_token: 'csrf' })
      if (url === '/api/auth/me') return jsonResponse({ user: { id: 2, username: 'player1', role: 'user' }, csrf_token: 'csrf' })
      return new Response('not found', { status: 404 })
    })
    vi.stubGlobal('fetch', fetchMock)

    renderRegisterPage()
    await fillForm('player1', 'long-enough-password', 'long-enough-password')

    expect(await screen.findByText('首页')).toBeInTheDocument()
    const urls = fetchMock.mock.calls.map(([input]) => String(input))
    expect(urls).toContain('/api/auth/register')
    expect(urls).toContain('/api/auth/login')
  })

  it('rejects mismatched confirmation without calling the API', async () => {
    const fetchMock = vi.fn(async () => new Response('not found', { status: 404 }))
    vi.stubGlobal('fetch', fetchMock)

    renderRegisterPage()
    await fillForm('player1', 'long-enough-password', 'different-password')

    expect(await screen.findByText('两次输入的密码不一致')).toBeInTheDocument()
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it('shows the server message when registration is closed', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () =>
        jsonResponse({ error: { code: 'registration_closed', message: '平台已关闭自助注册' } }, 403),
      ),
    )

    renderRegisterPage()
    await fillForm('player1', 'long-enough-password', 'long-enough-password')

    expect(await screen.findByText('平台已关闭自助注册')).toBeInTheDocument()
  })
})
