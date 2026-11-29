import { Button } from '@/components/ui/button'
import type { CheckState, GameboxView } from '@/lib/types'

const tone: Record<string, string> = {
  running: 'bg-emerald-500/80',
  stopped: 'bg-slate-600/80',
  error: 'bg-red-600/80',
  pending: 'bg-amber-500/70',
  creating: 'bg-amber-400/70',
  removed: 'bg-slate-800/80',
}

const checkTone: Record<string, string> = {
  ok: 'ring-2 ring-emerald-300',
  mumble: 'ring-2 ring-amber-300',
  down: 'ring-2 ring-red-400',
  error: 'ring-2 ring-red-600',
}

export function InstanceMatrix({
  boxes,
  checks,
  canWrite,
  pendingId,
  onReset,
}: {
  boxes: GameboxView[]
  checks: Record<number, CheckState>
  canWrite: boolean
  pendingId: number | null
  onReset: (id: number) => void
}) {
  const teams = Array.from(new Map(boxes.map((b) => [b.team_id, b.team_name])).entries())
  const targets = Array.from(new Map(boxes.map((b) => [b.target_id, b.target_name])).entries())
  const byKey = new Map(boxes.map((b) => [`${b.team_id}:${b.target_id}`, b]))

  return (
    <div className="overflow-x-auto">
      <div
        className="grid min-w-[36rem] gap-1"
        style={{ gridTemplateColumns: `8rem repeat(${targets.length}, minmax(7rem, 1fr))` }}
      >
        <span />
        {targets.map(([id, name]) => (
          <span key={id} className="truncate px-1 text-center text-xs text-slate-500">{name}</span>
        ))}
        {teams.map(([teamID, teamName]) => (
          <div key={teamID} className="contents">
            <span className="truncate py-1 text-sm text-slate-300">{teamName}</span>
            {targets.map(([targetID]) => {
              const item = byKey.get(`${teamID}:${targetID}`)
              if (!item) {
                return <span key={targetID} className="h-14 rounded bg-slate-800/40" />
              }
              const check = checks[item.id]
              return (
                <div key={targetID} className="space-y-1 rounded border border-white/10 p-1">
                  <span
                    data-testid={`cell-${teamID}-${targetID}`}
                    title={`${teamName} / ${item.target_name}: ${item.status}${check ? ` / ${check.status}` : ''}`}
                    className={`block h-6 rounded ${tone[item.status] ?? 'bg-slate-700'} ${check ? checkTone[check.status] ?? '' : ''}`}
                  />
                  {canWrite ? (
                    <Button
                      size="xs"
                      variant="outline"
                      aria-label={`重置 ${teamName} ${item.target_name}`}
                      disabled={pendingId === item.id}
                      onClick={() => onReset(item.id)}
                    >
                      重置
                    </Button>
                  ) : null}
                </div>
              )
            })}
          </div>
        ))}
      </div>
      {boxes.length === 0 ? <p className="text-sm text-slate-500">还没有实例。</p> : null}
    </div>
  )
}
