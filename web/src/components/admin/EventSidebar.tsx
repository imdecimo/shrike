import { Link } from '@tanstack/react-router'

const linkClass =
  'block rounded-lg px-3 py-2 text-sm text-slate-300 transition-colors hover:bg-white/5 hover:text-cyan-300 data-[status=active]:bg-cyan-400/10 data-[status=active]:text-cyan-300'

const items = [
  { to: '/admin/events/$eventId/overview', label: '概览' },
  { to: '/admin/events/$eventId/targets', label: '题目·靶机' },
  { to: '/admin/events/$eventId/teams', label: '参赛队伍' },
  { to: '/admin/events/$eventId/staff', label: 'Staff' },
  { to: '/admin/events/$eventId/ops', label: '运维台' },
  { to: '/admin/events/$eventId/audit', label: '审计' },
  { to: '/admin/events/$eventId/export', label: '导出' },
  { to: '/admin/events/$eventId/settings', label: '设置' },
] as const

export function EventSidebar({ eventId }: { eventId: number }) {
  const id = String(eventId)
  return (
    <aside className="w-48 shrink-0 border-r border-white/10 px-3 py-4">
      <p className="px-3 pb-2 text-xs font-medium tracking-wide text-slate-500">赛事工作区</p>
      <nav className="space-y-1">
        {items.map((item) => (
          <Link key={item.to} to={item.to} params={{ eventId: id }} className={linkClass}>
            {item.label}
          </Link>
        ))}
      </nav>
    </aside>
  )
}
