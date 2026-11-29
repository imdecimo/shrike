import type { SubmissionRow } from '@/lib/types'

export function AttackFeed({ submissions }: { submissions: SubmissionRow[] }) {
  return (
    <section className="rounded-2xl border border-white/10 bg-slate-900/80 p-5" aria-label="最新提交">
      <h2 className="mb-3 text-sm uppercase tracking-[0.3em] text-slate-400">攻击动态</h2>
      <ul className="space-y-2" aria-live="polite">
        {submissions.slice(0, 10).map((item) => (
          <li key={item.id} className="flex items-baseline justify-between gap-4 text-lg">
            <span className="truncate">
              <span className="font-semibold text-cyan-300">{item.submitter_team_name}</span>
              <span className="text-slate-500"> → </span>
              {item.victim_team_name}
              <span className="text-slate-500"> / </span>
              {item.target_name}
            </span>
            <span className="font-mono text-emerald-400">+{item.points}</span>
          </li>
        ))}
      </ul>
      {submissions.length === 0 && <p className="py-6 text-center text-slate-500">暂无提交</p>}
    </section>
  )
}
