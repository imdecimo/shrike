import { Link } from '@tanstack/react-router'
import { useMe } from '@/lib/auth'

export function PlatformOverviewPage() {
  const me = useMe()
  return (
    <section className="space-y-6">
      <div>
        <h1 className="text-2xl font-semibold">平台概览</h1>
        <p className="mt-1 text-sm text-slate-400">
          已登录为 {me.data?.user.username}（{me.data?.user.role}）。
        </p>
      </div>
      <div className="rounded-xl border border-white/10 bg-white/5 p-6">
        <p className="text-slate-300">平台基础服务运行正常。</p>
        <Link to="/admin/events" className="mt-3 inline-block text-sm text-cyan-300 hover:underline">
          进入赛事管理 →
        </Link>
      </div>
    </section>
  )
}
