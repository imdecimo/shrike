import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, Outlet, useNavigate, useRouterState } from '@tanstack/react-router'
import { useState } from 'react'
import { Avatar } from '@/components/Avatar'
import { Toaster } from '@/components/ui/sonner'
import { Button } from '@/components/ui/button'
import { api, setCSRFToken } from '@/lib/api'
import { useMe } from '@/lib/auth'
import { eventsApi } from '@/lib/events'

const navLinkClass =
  'text-slate-300 transition-colors hover:text-cyan-300 data-[status=active]:text-cyan-300'

function isSection(pathname: string, section: string): boolean {
  return pathname === section || pathname.startsWith(`${section}/`)
}

export function Root() {
  const pathname = useRouterState({ select: (state) => state.location.pathname })
  const me = useMe()
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const [loggingOut, setLoggingOut] = useState(false)

  const isPlatformAdmin = me.data?.user.role === 'platform_admin'
  const isAdminSection = isSection(pathname, '/admin')
  const isScreenSection = isSection(pathname, '/screen')
  const eventsQuery = useQuery({
    queryKey: ['admin-events'],
    queryFn: eventsApi.list,
    // 平台管理员直接看角色；普通用户只在可能管理赛事时探测一次列表（选手端为空）。
    enabled: !!me.data && !isPlatformAdmin && !isAdminSection && !isScreenSection,
    retry: false,
  })
  const showAdminLink = isPlatformAdmin || (eventsQuery.data?.events.length ?? 0) > 0

  async function logout() {
    setLoggingOut(true)
    try {
      await api('/auth/logout', { method: 'POST' })
    } catch {
      // 会话可能已失效；本地状态照常清理。
    } finally {
      setCSRFToken('')
      queryClient.setQueryData(['me'], null)
      queryClient.removeQueries({ queryKey: ['admin-events'] })
      setLoggingOut(false)
      await navigate({ to: '/login' })
    }
  }

  if (isScreenSection) {
    return <Outlet />
  }
  return (
    <div className="min-h-full">
      <header className="border-b border-white/10 px-6 py-4">
        <div className="mx-auto flex w-full max-w-6xl items-center gap-8">
          <Link to="/" className="text-lg font-semibold tracking-wide text-cyan-300">
            Shrike
          </Link>
          <nav className="flex items-center gap-5 text-sm">
            {isAdminSection ? (
              <Link to="/play" className={navLinkClass}>
                选手视图
              </Link>
            ) : me.data && showAdminLink ? (
              <Link to="/admin" className={navLinkClass}>
                管理
              </Link>
            ) : null}
          </nav>
          <div className="ml-auto flex items-center gap-3 text-sm text-slate-400">
            {me.data ? (
              <>
                <Link to="/account/profile" className="flex items-center gap-2">
                  <Avatar username={me.data.user.username} avatarUrl={me.data.user.avatar_url} size="sm" />
                  <span>{me.data.user.username}</span>
                </Link>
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
