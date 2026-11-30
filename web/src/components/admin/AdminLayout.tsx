import { Navigate, Outlet, useRouterState } from '@tanstack/react-router'
import { useMe } from '@/lib/auth'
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

  if (me.isLoading) return <p className="p-6 text-sm text-slate-400">正在加载…</p>
  if (!me.data) return <Navigate to="/login" />

  // '/admin/' 也是平台概览；比较前去掉多余尾部斜杠。
  const normalized = pathname.replace(/\/+$/, '') || '/'
  const isPlatformAdmin = me.data.user.role === 'platform_admin'
  if (!isPlatformAdmin && isPlatformOnlyPath(normalized)) {
    return <Navigate to="/admin/events" />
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
