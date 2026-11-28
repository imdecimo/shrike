import { Navigate, createRootRoute, createRoute, createRouter } from '@tanstack/react-router'
import { Root } from './components/AppShell'
import { ErrorState } from './components/ErrorState'
import { useMe, useSetupStatus } from './lib/auth'
import { AdminPage } from './pages/AdminPage'
import { LoginPage } from './pages/LoginPage'
import { SetupPage } from './pages/SetupPage'

const rootRoute = createRootRoute({ component: Root })

function HomeRedirect() {
  const me = useMe()
  const status = useSetupStatus()

  if (me.isLoading || status.isLoading) {
    return <p className="p-8">正在进入控制台…</p>
  }
  if (me.isError || status.isError) {
    return (
      <div className="py-8">
        <ErrorState
          message="无法获取平台状态，请确认后端服务是否正常，然后重试。"
          onRetry={() => {
            void status.refetch()
            void me.refetch()
          }}
          retrying={me.isFetching || status.isFetching}
        />
      </div>
    )
  }
  if (status.data?.needs_setup) {
    return <Navigate to="/setup" />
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
