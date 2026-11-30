import { Navigate, createRootRoute, createRoute, createRouter } from '@tanstack/react-router'
import { Root } from './components/AppShell'
import { ErrorState } from './components/ErrorState'
import { useMe, useSetupStatus } from './lib/auth'
import { AdminLayout } from './components/admin/AdminLayout'
import { EventDetailPage } from './pages/admin/EventDetailPage'
import { EventLivePage } from './pages/admin/EventLivePage'
import { EventsPage } from './pages/admin/EventsPage'
import { PlatformAuditPage } from './pages/admin/PlatformAuditPage'
import { PlatformOverviewPage } from './pages/admin/PlatformOverviewPage'
import { LoginPage } from './pages/LoginPage'
import { PasswordPage } from './pages/PasswordPage'
import { RegisterPage } from './pages/RegisterPage'
import { UsersPage } from './pages/admin/UsersPage'
import { PlayPage } from './pages/play/PlayPage'
import { PlayScoreboardPage } from './pages/play/PlayScoreboardPage'
import { PlayTeamPage } from './pages/play/PlayTeamPage'
import { ScreenPage } from './pages/screen/ScreenPage'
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
  if (!me.data) {
    return <Navigate to="/login" />
  }
  return me.data.user.role === 'platform_admin' ? <Navigate to="/admin" /> : <Navigate to="/play" />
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

const registerRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/register',
  component: RegisterPage,
})

const setupRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/setup',
  component: SetupPage,
})

const adminRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/admin',
  component: AdminLayout,
})

const adminIndexRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: '/',
  component: PlatformOverviewPage,
})

const adminUsersRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: '/users',
  component: UsersPage,
})

const adminAuditRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: '/audit',
  component: PlatformAuditPage,
})

const passwordRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/account/password',
  component: PasswordPage,
})

const adminEventsRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: '/events',
  component: EventsPage,
})

const adminEventDetailRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: '/events/$eventId',
  component: EventDetailPage,
})

const adminEventLiveRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: '/events/$eventId/live',
  component: EventLivePage,
})

const screenRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/screen',
  component: ScreenPage,
})

const playRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/play',
  component: PlayPage,
})

const playTeamRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/play/team',
  component: PlayTeamPage,
})

const playScoreboardRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/play/scoreboard',
  component: PlayScoreboardPage,
})

export const router = createRouter({
  routeTree: rootRoute.addChildren([
    indexRoute,
    loginRoute,
    registerRoute,
    setupRoute,
    adminRoute.addChildren([
      adminIndexRoute,
      adminUsersRoute,
      adminAuditRoute,
      adminEventsRoute,
      adminEventDetailRoute,
      adminEventLiveRoute,
    ]),
    screenRoute,
    playRoute,
    playTeamRoute,
    playScoreboardRoute,
    passwordRoute,
  ]),
})

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}
