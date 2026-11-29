import type { CheckState, GameboxState } from '@/lib/types'

const cellClass: Record<string, string> = {
  ok: 'bg-emerald-500/80',
  mumble: 'bg-amber-400/80',
  down: 'bg-red-500/80',
  error: 'bg-red-700/80',
}

export function SlaMatrix({
  gameboxes,
  checks,
}: {
  gameboxes: GameboxState[]
  checks: Record<number, CheckState>
}) {
  const teams = Array.from(new Map(gameboxes.map((box) => [box.team_id, box.team_name])).entries())
  const targets = Array.from(new Map(gameboxes.map((box) => [box.target_id, box.target_name])).entries())
  const byKey = new Map(gameboxes.map((box) => [`${box.team_id}:${box.target_id}`, box]))

  return (
    <section className="rounded-2xl border border-white/10 bg-slate-900/80 p-5" aria-label="服务矩阵">
      <h2 className="mb-3 text-sm uppercase tracking-[0.3em] text-slate-400">服务状态</h2>
      <div className="grid gap-1" style={{ gridTemplateColumns: `8rem repeat(${targets.length}, minmax(0, 1fr))` }}>
        <span />
        {targets.map(([id, name]) => (
          <span key={id} className="truncate px-1 text-center text-xs text-slate-500">
            {name}
          </span>
        ))}
        {teams.map(([teamID, teamName]) => (
          <div key={teamID} className="contents">
            <span className="truncate py-1 text-sm text-slate-300">{teamName}</span>
            {targets.map(([targetID]) => {
              const box = byKey.get(`${teamID}:${targetID}`)
              const check = box ? checks[box.id] : undefined
              const status = box?.status ?? 'missing'
              const tone = status !== 'running' ? 'bg-slate-700/70' : (check?.status ?? 'pending')
              return (
                <span
                  key={targetID}
                  data-testid={`cell-${teamID}-${targetID}`}
                  title={box ? `${teamName} / ${box.target_name}: ${check?.status ?? status}` : '未部署'}
                  className={`h-7 rounded ${cellClass[tone] ?? 'bg-slate-700/70'}`}
                />
              )
            })}
          </div>
        ))}
      </div>
      {gameboxes.length === 0 && <p className="py-6 text-center text-slate-500">暂无靶机</p>}
    </section>
  )
}
