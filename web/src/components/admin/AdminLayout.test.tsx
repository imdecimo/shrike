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

function stubMe(role: string | null, events?: { id: number }[]) {
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input)
      if (url === '/api/auth/me') {
        if (!role) {
          return new Response(JSON.stringify({ error: { code: 'unauthorized', message: '未登录' } }), {
            status: 401,
            headers: { 'Content-Type': 'application/json' },
          })
        }
        return json({ user: { id: 1, username: 'someone', role }, csrf_token: 't' })
      }
      if (url === '/api/admin/events') {
        return json({ events: events ?? [] })
      }
      return new Response('not found', { status: 404 })
    }),
  )
}

function renderAdmin(initial: string) {
  const rootRoute = createRootRoute({ component: Outlet })
  const layoutRoute = createRoute({ getParentRoute: () => rootRoute, path: '/admin', component: AdminLayout })
  const page = (title: string) => () => <h1>{title}</h1>
  const eventRoute = createRoute({
    getParentRoute: () => layoutRoute,
    path: '/events/$eventId',
    component: () => <Outlet />,
  })
  const router = createRouter({
    routeTree: rootRoute.addChildren([
      layoutRoute.addChildren([
        createRoute({ getParentRoute: () => layoutRoute, path: '/', component: page('平台概览页') }),
        createRoute({ getParentRoute: () => layoutRoute, path: '/events', component: page('赛事') }),
        createRoute({ getParentRoute: () => layoutRoute, path: '/users', component: page('用户管理') }),
        createRoute({ getParentRoute: () => layoutRoute, path: '/audit', component: page('平台审计页') }),
        eventRoute.addChildren([
          createRoute({
            getParentRoute: () => eventRoute,
            path: '/overview',
            component: page('比赛总览页'),
          }),
        ]),
      ]),
      createRoute({ getParentRoute: () => rootRoute, path: '/play', component: page('选手首页') }),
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

it('sends non-platform users without events from /admin to the player view', async () => {
  stubMe('user', [])
  renderAdmin('/admin')
  expect(await screen.findByRole('heading', { name: '选手首页' })).toBeInTheDocument()
  expect(screen.queryByText('平台概览页')).toBeNull()
  expect(screen.queryByText('平台管理')).toBeNull()
})

it('sends non-platform users without events from /admin/ to the player view', async () => {
  stubMe('user', [])
  renderAdmin('/admin/')
  expect(await screen.findByRole('heading', { name: '选手首页' })).toBeInTheDocument()
  expect(screen.queryByText('平台概览页')).toBeNull()
})

it('sends non-platform users without events from /admin/events to the player view', async () => {
  stubMe('user', [])
  renderAdmin('/admin/events')
  expect(await screen.findByRole('heading', { name: '选手首页' })).toBeInTheDocument()
  expect(screen.queryByRole('heading', { name: '赛事' })).toBeNull()
})

it('sends non-platform users without events from an event URL to the player view', async () => {
  stubMe('user', [])
  renderAdmin('/admin/events/7/overview')
  expect(await screen.findByRole('heading', { name: '选手首页' })).toBeInTheDocument()
  expect(screen.queryByText('比赛总览页')).toBeNull()
})

it('sends non-platform users with events from a platform-only subpage to the event list', async () => {
  stubMe('user', [{ id: 7 }])
  renderAdmin('/admin/users')
  expect(await screen.findByRole('heading', { name: '赛事' })).toBeInTheDocument()
  expect(screen.queryByText('用户管理')).toBeNull()
  expect(screen.queryByRole('link', { name: '用户' })).toBeNull()
  expect(screen.queryByRole('link', { name: '概览' })).toBeNull()
})

it('keeps non-platform users with events on the event list', async () => {
  stubMe('user', [{ id: 7 }])
  renderAdmin('/admin/events')
  expect(await screen.findByRole('heading', { name: '赛事' })).toBeInTheDocument()
  expect(screen.getByText('平台管理')).toBeInTheDocument()
})

it('skips the platform sidebar inside an event workspace route', async () => {
  stubMe('user', [{ id: 7 }])
  renderAdmin('/admin/events/7/overview')
  expect(await screen.findByText('比赛总览页')).toBeInTheDocument()
  expect(screen.queryByText('平台管理')).toBeNull()
})

it('skips the platform sidebar inside an event workspace route for a platform admin', async () => {
  stubMe('platform_admin')
  renderAdmin('/admin/events/5/overview')
  expect(await screen.findByText('比赛总览页')).toBeInTheDocument()
  expect(screen.queryByText('平台管理')).toBeNull()
})

it('redirects unauthenticated visitors to login', async () => {
  stubMe(null)
  renderAdmin('/admin')
  expect(await screen.findByText('登录页')).toBeInTheDocument()
})
