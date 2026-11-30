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
import { afterEach, expect, it, vi } from 'vitest'
import { AdminLayout } from './AdminLayout'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const json = (body: unknown) =>
  new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })

function stubMe(role: string | null) {
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL) => {
      if (String(input) === '/api/auth/me') {
        if (!role) {
          return new Response(JSON.stringify({ error: { code: 'unauthorized', message: '未登录' } }), {
            status: 401,
            headers: { 'Content-Type': 'application/json' },
          })
        }
        return json({ user: { id: 1, username: 'someone', role }, csrf_token: 't' })
      }
      return new Response('not found', { status: 404 })
    }),
  )
}

function renderAdmin(initial: string) {
  const rootRoute = createRootRoute({ component: Outlet })
  const layoutRoute = createRoute({ getParentRoute: () => rootRoute, path: '/admin', component: AdminLayout })
  const page = (title: string) => () => <h1>{title}</h1>
  const router = createRouter({
    routeTree: rootRoute.addChildren([
      layoutRoute.addChildren([
        createRoute({ getParentRoute: () => layoutRoute, path: '/', component: page('平台概览页') }),
        createRoute({ getParentRoute: () => layoutRoute, path: '/events', component: page('赛事') }),
        createRoute({ getParentRoute: () => layoutRoute, path: '/users', component: page('用户管理') }),
        createRoute({ getParentRoute: () => layoutRoute, path: '/audit', component: page('平台审计页') }),
        createRoute({ getParentRoute: () => layoutRoute, path: '/events/$eventId', component: page('赛事工作区') }),
      ]),
      createRoute({ getParentRoute: () => rootRoute, path: '/login', component: page('登录页') }),
    ]),
    history: createMemoryHistory({ initialEntries: [initial] }),
    scrollRestoration: false,
  })
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
}

it('renders the platform sidebar for a platform admin', async () => {
  stubMe('platform_admin')
  renderAdmin('/admin/audit')
  expect(await screen.findByText('平台审计页')).toBeInTheDocument()
  expect(screen.getByText('平台管理')).toBeInTheDocument()
  expect(screen.getByRole('link', { name: '概览' })).toBeInTheDocument()
})

it('sends non-platform users from /admin to the event list without platform entries', async () => {
  stubMe('user')
  renderAdmin('/admin')
  expect(await screen.findByRole('heading', { name: '赛事' })).toBeInTheDocument()
  expect(screen.queryByRole('link', { name: '用户' })).toBeNull()
  expect(screen.queryByRole('link', { name: '概览' })).toBeNull()
})

it('sends non-platform users from /admin/ to the event list', async () => {
  stubMe('user')
  renderAdmin('/admin/')
  expect(await screen.findByRole('heading', { name: '赛事' })).toBeInTheDocument()
  expect(screen.queryByText('平台概览页')).toBeNull()
})

it('sends non-platform users from a platform-only subpage to the event list', async () => {
  stubMe('user')
  renderAdmin('/admin/users')
  expect(await screen.findByRole('heading', { name: '赛事' })).toBeInTheDocument()
  expect(screen.queryByText('用户管理')).toBeNull()
})

it('skips the platform sidebar inside an event workspace route', async () => {
  stubMe('platform_admin')
  renderAdmin('/admin/events/5')
  expect(await screen.findByText('赛事工作区')).toBeInTheDocument()
  expect(screen.queryByText('平台管理')).toBeNull()
})

it('redirects unauthenticated visitors to login', async () => {
  stubMe(null)
  renderAdmin('/admin')
  expect(await screen.findByText('登录页')).toBeInTheDocument()
})
