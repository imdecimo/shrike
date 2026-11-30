import { Link, Outlet } from '@tanstack/react-router'

export function PlayerLayout() {
  return (
    <div className="space-y-6">
      <nav className="flex gap-5 border-b border-white/10 pb-3 text-sm">
        <Link to="/play" activeOptions={{ exact: true }} className="text-slate-300 hover:text-cyan-300 data-[status=active]:text-cyan-300">
          比赛
        </Link>
        <Link to="/play/team" className="text-slate-300 hover:text-cyan-300 data-[status=active]:text-cyan-300">
          我的队伍
        </Link>
        <Link to="/play/scoreboard" className="text-slate-300 hover:text-cyan-300 data-[status=active]:text-cyan-300">
          实时榜单
        </Link>
      </nav>
      <Outlet />
    </div>
  )
}
