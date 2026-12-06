import { Navigate, createRootRoute, createRoute, createRouter, useParams } from '@tanstack/react-router'
import { Root } from './components/AppShell'
import { ErrorState } from './components/ErrorState'
import { PlayerLayout } from './components/PlayerLayout'
import { AdminLayout } from './components/admin/AdminLayout'
import { EventLayout } from './components/admin/EventLayout'
import { useMe, useSetupStatus } from './lib/auth'
import { EventAuditPage } from './pages/admin/EventAuditPage'
import { EventExportPage } from './pages/admin/EventExportPage'
import { EventOpsPage } from './pages/admin/EventOpsPage'
import { EventOverviewPage } from './pages/admin/EventOverviewPage'
import { EventSettingsPage } from './pages/admin/EventSettingsPage'
import { EventStaffPage } from './pages/admin/EventStaffPage'
import { EventTargetsPage } from './pages/admin/EventTargetsPage'
import { EventTeamsPage } from './pages/admin/EventTeamsPage'
import { EventsPage } from './pages/admin/EventsPage'
import { PlatformAuditPage } from './pages/admin/PlatformAuditPage'
import { PlatformOverviewPage } from './pages/admin/PlatformOverviewPage'
import { LoginPage } from './pages/LoginPage'
import { PasswordPage } from './pages/PasswordPage'
import { ProfilePage } from './pages/ProfilePage'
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

const profileRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/account/profile',
  component: ProfilePage,
})

const adminEventsRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: '/events',
  component: EventsPage,
})

function EventOverviewRedirect() {
  const { eventId } = useParams({ from: '/admin/events/$eventId' })
  return <Navigate to="/admin/events/$eventId/overview" params={{ eventId }} replace />
}

function EventLiveRedirect() {
  const { eventId } = useParams({ from: '/admin/events/$eventId/live' })
  return <Navigate to="/admin/events/$eventId/ops" params={{ eventId }} replace />
}

const eventLayoutRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: '/events/$eventId',
  component: EventLayout,
})

const eventIndexRoute = createRoute({
  getParentRoute: () => eventLayoutRoute,
  path: '/',
  component: EventOverviewRedirect,
})

const eventOverviewRoute = createRoute({
  getParentRoute: () => eventLayoutRoute,
  path: '/overview',
  component: EventOverviewPage,
})

const eventTargetsRoute = createRoute({
  getParentRoute: () => eventLayoutRoute,
  path: '/targets',
  component: EventTargetsPage,
})

const eventTeamsRoute = createRoute({
  getParentRoute: () => eventLayoutRoute,
  path: '/teams',
  component: EventTeamsPage,
})

const eventStaffRoute = createRoute({
  getParentRoute: () => eventLayoutRoute,
  path: '/staff',
  component: EventStaffPage,
})

const eventOpsRoute = createRoute({
  getParentRoute: () => eventLayoutRoute,
  path: '/ops',
  component: EventOpsPage,
})

const eventAuditRoute = createRoute({
  getParentRoute: () => eventLayoutRoute,
  path: '/audit',
  component: EventAuditPage,
})

const eventExportRoute = createRoute({
  getParentRoute: () => eventLayoutRoute,
  path: '/export',
  component: EventExportPage,
})

const eventSettingsRoute = createRoute({
  getParentRoute: () => eventLayoutRoute,
  path: '/settings',
  component: EventSettingsPage,
})

const eventLiveRoute = createRoute({
  getParentRoute: () => eventLayoutRoute,
  path: '/live',
  component: EventLiveRedirect,
})

const screenRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/screen',
  component: ScreenPage,
})

const playLayoutRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/play',
  component: PlayerLayout,
})

const playRoute = createRoute({
  getParentRoute: () => playLayoutRoute,
  path: '/',
  component: PlayPage,
})

const playTeamRoute = createRoute({
  getParentRoute: () => playLayoutRoute,
  path: '/team',
  component: PlayTeamPage,
})

const playScoreboardRoute = createRoute({
  getParentRoute: () => playLayoutRoute,
  path: '/scoreboard',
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
      eventLayoutRoute.addChildren([
        eventIndexRoute,
        eventOverviewRoute,
        eventTargetsRoute,
        eventTeamsRoute,
        eventStaffRoute,
        eventOpsRoute,
        eventAuditRoute,
        eventExportRoute,
        eventSettingsRoute,
        eventLiveRoute,
      ]),
    ]),
    screenRoute,
    playLayoutRoute.addChildren([playRoute, playTeamRoute, playScoreboardRoute]),
    passwordRoute,
    profileRoute,
  ]),
})

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}
