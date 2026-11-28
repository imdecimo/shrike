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

function AdminEventsShell() {
  return (
    <section className="space-y-2">
      <h1 className="text-2xl font-semibold">赛事</h1>
      <p className="text-sm text-slate-400">赛事列表即将上线。</p>
    </section>
  )
}

function AdminEventDetailShell() {
  const { eventId } = adminEventDetailRoute.useParams()
  return (
    <section className="space-y-2">
      <h1 className="text-2xl font-semibold">赛事详情</h1>
      <p className="text-sm text-slate-400">赛事 #{eventId} 的详情页即将上线。</p>
    </section>
  )
}

const adminEventsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/admin/events',
  component: AdminEventsShell,
})

const adminEventDetailRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/admin/events/$eventId',
  component: AdminEventDetailShell,
})

export const router = createRouter({
  routeTree: rootRoute.addChildren([
    indexRoute,
    loginRoute,
    setupRoute,
    adminRoute,
    adminEventsRoute,
    adminEventDetailRoute,
  ]),
})

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}
