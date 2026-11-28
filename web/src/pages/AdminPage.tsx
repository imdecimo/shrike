import { Link, useNavigate } from '@tanstack/react-router'
import { useEffect } from 'react'
import { ErrorState } from '@/components/ErrorState'
import { useMe } from '@/lib/auth'

export function AdminPage() {
  const me = useMe()
  const navigate = useNavigate()

  useEffect(() => {
    if (me.isSuccess && !me.data) {
      void navigate({ to: '/login' })
    }
  }, [me.isSuccess, me.data, navigate])

  if (me.isError) {
    return (
      <ErrorState
        message="无法加载当前用户信息，请确认后端服务是否正常，然后重试。"
        onRetry={() => {
          void me.refetch()
        }}
        retrying={me.isFetching}
      />
    )
  }
  if (me.isLoading) {
    return <p className="text-slate-400">加载中…</p>
  }
  if (!me.data) {
    return null
  }

  return (
    <section className="space-y-6">
      <div>
        <h1 className="text-2xl font-semibold">控制台</h1>
        <p className="mt-1 text-sm text-slate-400">
          已登录为 {me.data.user.username}（{me.data.user.role}）。赛事生命周期、靶机与队伍配置请前往「赛事」。
        </p>
      </div>
      <div className="rounded-xl border border-white/10 bg-white/5 p-6">
        <p className="text-slate-300">平台基础服务运行正常。</p>
        <Link
          to="/admin/events"
          className="mt-3 inline-block text-sm text-cyan-300 hover:underline"
        >
          进入赛事管理 →
        </Link>
      </div>
    </section>
  )
}
