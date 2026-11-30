import { useQueryClient } from '@tanstack/react-query'
import { Link, Outlet, useNavigate, useRouterState } from '@tanstack/react-router'
import { useState } from 'react'
import { Toaster } from '@/components/ui/sonner'
import { Button } from '@/components/ui/button'
import { api, setCSRFToken } from '@/lib/api'
import { useMe } from '@/lib/auth'

const navLinkClass =
  'text-slate-300 transition-colors hover:text-cyan-300 data-[status=active]:text-cyan-300'

export function Root() {
  const pathname = useRouterState({ select: (state) => state.location.pathname })
  const me = useMe()
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const [loggingOut, setLoggingOut] = useState(false)

  async function logout() {
    setLoggingOut(true)
    try {
      await api('/auth/logout', { method: 'POST' })
    } catch {
      // 会话可能已失效；本地状态照常清理。
    } finally {
      setCSRFToken('')
      queryClient.setQueryData(['me'], null)
      setLoggingOut(false)
      await navigate({ to: '/login' })
    }
  }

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
            {me.data?.user.role === 'platform_admin' ? (
              <Link to="/admin/users" className={navLinkClass}>
                用户
              </Link>
            ) : null}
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
          <div className="ml-auto flex items-center gap-3 text-sm text-slate-400">
            {me.data ? (
              <>
                <span>{me.data.user.username}</span>
                <Link to="/account/password" className="text-cyan-300 hover:underline">
                  修改密码
                </Link>
                <Button variant="ghost" size="sm" onClick={() => void logout()} disabled={loggingOut}>
                  退出登录
                </Button>
              </>
            ) : (
              <Link to="/login" className="text-cyan-300 hover:underline">
                登录
              </Link>
            )}
          </div>
        </div>
      </header>
      <main className="mx-auto w-full max-w-6xl p-6">
        <Outlet />
      </main>
      <Toaster theme="dark" />
    </div>
  )
}
