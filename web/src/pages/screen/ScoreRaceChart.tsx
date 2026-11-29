import type { ScorePoint, ScoreRow } from '@/lib/types'

const palette = ['#22d3ee', '#f472b6', '#facc15', '#a3e635', '#c084fc', '#fb923c']

export type Series = { teamID: number; name: string; points: { x: number; y: number }[] }

export function buildSeries(history: ScorePoint[], scores: ScoreRow[]): Series[] {
  const names = new Map(scores.map((row) => [row.team_id, row.team_name]))
  const byTeam = new Map<number, { x: number; y: number }[]>()
  for (const point of history) {
    if (!byTeam.has(point.team_id)) byTeam.set(point.team_id, [])
    byTeam.get(point.team_id)!.push({ x: point.round_seq, y: point.cumulative_total })
  }
  return Array.from(byTeam.entries()).map(([teamID, points]) => ({
    teamID,
    name: names.get(teamID) ?? `#${teamID}`,
    points: points.sort((a, b) => a.x - b.x),
  }))
}

export function ScoreRaceChart({ history, scores }: { history: ScorePoint[]; scores: ScoreRow[] }) {
  const series = buildSeries(history, scores)
  const xs = series.flatMap((item) => item.points.map((point) => point.x))
  const ys = series.flatMap((item) => item.points.map((point) => point.y))
  const minX = Math.min(...xs, 1)
  const maxX = Math.max(...xs, minX + 1)
  const maxY = Math.max(...ys, 1)

  const x = (value: number) => 40 + ((value - minX) / (maxX - minX)) * 560
  const y = (value: number) => 200 - (value / maxY) * 160

  return (
    <section className="rounded-2xl border border-white/10 bg-slate-900/80 p-5" aria-label="积分曲线">
      <h2 className="mb-3 text-sm uppercase tracking-[0.3em] text-slate-400">积分曲线</h2>
      {series.length === 0 ? (
        <p className="py-10 text-center text-slate-500">等待第一回合结算</p>
      ) : (
        <svg viewBox="0 0 640 220" role="img" aria-label="各队累计积分曲线">
          {[0, 0.5, 1].map((ratio) => (
            <line
              key={ratio}
              x1={40}
              x2={600}
              y1={200 - ratio * 160}
              y2={200 - ratio * 160}
              stroke="#334155"
              strokeDasharray="4 6"
            />
          ))}
          {series.map((item, index) => (
            <polyline
              key={item.teamID}
              data-testid={`series-${item.teamID}`}
              fill="none"
              stroke={palette[index % palette.length]}
              strokeWidth={2.5}
              points={item.points.map((point) => `${x(point.x)},${y(point.y)}`).join(' ')}
            />
          ))}
        </svg>
      )}
      <ul className="mt-2 flex flex-wrap gap-4 text-sm">
        {series.map((item, index) => (
          <li key={item.teamID} className="flex items-center gap-2 text-slate-300">
            <span className="h-2 w-4 rounded" style={{ background: palette[index % palette.length] }} />
            {item.name}
          </li>
        ))}
      </ul>
    </section>
  )
}
