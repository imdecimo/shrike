import { Link } from '@tanstack/react-router'

const linkClass =
  'block rounded-lg px-3 py-2 text-sm text-slate-300 transition-colors hover:bg-white/5 hover:text-cyan-300 data-[status=active]:bg-cyan-400/10 data-[status=active]:text-cyan-300'

export function AdminSidebar({ isPlatformAdmin }: { isPlatformAdmin: boolean }) {
  return (
    <aside className="w-48 shrink-0 border-r border-white/10 px-3 py-4">
      <p className="px-3 pb-2 text-xs font-medium tracking-wide text-slate-500">平台管理</p>
      <nav className="space-y-1">
        {isPlatformAdmin ? (
          <Link to="/admin" activeOptions={{ exact: true }} className={linkClass}>
            概览
          </Link>
        ) : null}
        <Link to="/admin/events" className={linkClass}>
          赛事
        </Link>
        {isPlatformAdmin ? (
          <>
            <Link to="/admin/users" className={linkClass}>
              用户
            </Link>
            <Link to="/admin/audit" className={linkClass}>
              审计
            </Link>
          </>
        ) : null}
      </nav>
    </aside>
  )
}
