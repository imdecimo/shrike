import { Link, Outlet, useRouterState } from '@tanstack/react-router'
import { Toaster } from '@/components/ui/sonner'

const navLinkClass =
  'text-slate-300 transition-colors hover:text-cyan-300 data-[status=active]:text-cyan-300'

export function Root() {
  const pathname = useRouterState({ select: (state) => state.location.pathname })
  if (pathname.startsWith('/screen')) {
    return <Outlet />
  }
  return (
    <div className="min-h-full">
      <header className="border-b border-white/10 px-6 py-4">
        <div className="mx-auto flex w-full max-w-6xl items-center gap-8">
          <Link to="/admin" className="text-lg font-semibold tracking-wide text-cyan-300">
            Shrike
          </Link>
          <nav className="flex items-center gap-5 text-sm">
            <Link to="/admin" activeOptions={{ exact: true }} className={navLinkClass}>
              控制台
            </Link>
            <Link to="/admin/events" className={navLinkClass}>
              赛事
            </Link>
            <Link to="/play" className={navLinkClass}>
              我的比赛
            </Link>
            <Link to="/play/team" className={navLinkClass}>
              我的队伍
            </Link>
            <Link to="/play/scoreboard" className={navLinkClass}>
              实时榜单
            </Link>
          </nav>
        </div>
      </header>
      <main className="mx-auto w-full max-w-6xl p-6">
        <Outlet />
      </main>
      <Toaster theme="dark" />
    </div>
  )
}
