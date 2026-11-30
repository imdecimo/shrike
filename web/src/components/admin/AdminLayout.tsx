import { useQuery } from '@tanstack/react-query'
import { Navigate, Outlet, useRouterState } from '@tanstack/react-router'
import { useMe } from '@/lib/auth'
import { eventsApi } from '@/lib/events'
import { AdminSidebar } from './AdminSidebar'

const platformOnly = ['/admin', '/admin/users', '/admin/audit']

function isPlatformOnlyPath(pathname: string): boolean {
  // '/admin' 只做精确匹配：用 '/admin/' 前缀会把 /admin/events 也算成平台页。
  if (pathname === '/admin') return true
  return platformOnly
    .filter((p) => p !== '/admin')
    .some((p) => pathname === p || pathname.startsWith(`${p}/`))
}

export function AdminLayout() {
  const pathname = useRouterState({ select: (state) => state.location.pathname })
  const me = useMe()
  const isPlatformAdmin = me.data?.user.role === 'platform_admin'

  // 后端对选手也返回 200 + 空列表，所以非平台账号进入 /admin 前先探测能否管理赛事。
  const eventsQuery = useQuery({
    queryKey: ['admin-events'],
    queryFn: eventsApi.list,
    enabled: !!me.data && !isPlatformAdmin,
    retry: false,
  })

  if (me.isLoading) return <p className="p-6 text-sm text-slate-400">正在加载…</p>
  if (!me.data) return <Navigate to="/login" />

  // '/admin/' 也是平台概览；比较前去掉多余尾部斜杠。
  const normalized = pathname.replace(/\/+$/, '') || '/'

  if (!isPlatformAdmin) {
    if (eventsQuery.isLoading) {
      return <p className="p-6 text-sm text-slate-400">正在确认赛事权限…</p>
    }
    // 没有可管理的赛事就是普通选手，回到选手视图，避免暴露管理外壳。
    if (!eventsQuery.data || eventsQuery.data.events.length === 0) {
      return <Navigate to="/play" />
    }
    if (isPlatformOnlyPath(normalized)) {
      return <Navigate to="/admin/events" />
    }
  }

  // 赛事工作区由 EventLayout 自己提供侧栏（Task 2）；这里先跳过平台侧栏。
  if (/^\/admin\/events\/[^/]+/.test(normalized)) {
    return <Outlet />
  }

  return (
    <div className="flex min-h-[70vh]">
      <AdminSidebar isPlatformAdmin={isPlatformAdmin} />
      <div className="min-w-0 flex-1 p-6">
        <Outlet />
      </div>
    </div>
  )
}
