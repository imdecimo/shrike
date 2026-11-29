import type { ScoreRow } from '@/lib/types'

export function ScoreBoard({ scores }: { scores: ScoreRow[] }) {
  return (
    <section className="rounded-2xl border border-white/10 bg-slate-900/80 p-5" aria-label="实时排行榜">
      <h2 className="mb-3 text-sm uppercase tracking-[0.3em] text-slate-400">实时排行</h2>
      <table className="w-full text-left">
        <thead>
          <tr className="text-xs uppercase tracking-widest text-slate-500">
            <th className="w-16 py-2">#</th>
            <th>队伍</th>
            <th className="w-24 text-right">攻击</th>
            <th className="w-28 text-right">总分</th>
          </tr>
        </thead>
        <tbody>
          {scores.map((row) => (
            <tr
              key={row.team_id}
              className="border-t border-white/5 transition-transform duration-700 ease-out motion-reduce:transition-none"
              data-testid={`score-row-${row.team_id}`}
            >
              <td className="py-3 font-mono text-xl text-slate-500">{row.rank}</td>
              <td className="py-3 text-xl font-medium">{row.team_name}</td>
              <td className="py-3 text-right font-mono text-cyan-300">+{row.live_attack}</td>
              <td className="py-3 text-right font-mono text-2xl font-bold text-slate-100">
                {row.live_total}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      {scores.length === 0 && <p className="py-6 text-center text-slate-500">暂无分数</p>}
    </section>
  )
}
