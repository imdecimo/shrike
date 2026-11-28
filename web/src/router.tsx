import { Navigate, createRootRoute, createRoute, createRouter } from '@tanstack/react-router'
import { Root } from './components/AppShell'
import { useMe } from './lib/auth'
import { AdminPage } from './pages/AdminPage'
import { LoginPage } from './pages/LoginPage'
import { SetupPage } from './pages/SetupPage'

const rootRoute = createRootRoute({ component: Root })

function HomeRedirect() {
  const me = useMe()
  if (me.isLoading) {
    return <p className="p-8">正在进入控制台…</p>
  }
  return <Navigate to={me.data ? '/admin' : '/login'} />
}

const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/',
  component: HomeRedirect,
})

const loginRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/login',
  component: LoginPage,
})

const setupRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/setup',
  component: SetupPage,
})

const adminRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/admin',
  component: AdminPage,
})

export const router = createRouter({
  routeTree: rootRoute.addChildren([indexRoute, loginRoute, setupRoute, adminRoute]),
})

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}
