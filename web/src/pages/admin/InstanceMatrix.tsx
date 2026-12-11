import { CopyButton } from '@/components/CopyButton'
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

const checkLabels: Record<string, string> = {
  ok: '正常',
  mumble: '抖动',
  down: '宕机',
  error: '错误',
}

export function InstanceMatrix({
  boxes,
  checks,
  emptyMessage = '还没有实例。',
  canReset,
  pendingId,
  onReset,
}: {
  boxes: GameboxView[]
  checks: Record<number, CheckState>
  emptyMessage?: string | null
  canReset: boolean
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
        style={{ gridTemplateColumns: `8rem repeat(${targets.length}, minmax(7rem, 1fr)) 14rem` }}
      >
        <span />
        {targets.map(([id, name]) => (
          <span key={id} className="truncate px-1 text-center text-xs text-slate-500">{name}</span>
        ))}
        <span className="px-1 text-center text-xs text-slate-500">SSH</span>
        {teams.map(([teamID, teamName]) => {
          const sshBoxes = targets.flatMap(([targetID]) => {
            const item = byKey.get(`${teamID}:${targetID}`)
            return item?.ssh ? [{ id: item.id, targetName: item.target_name, ssh: item.ssh }] : []
          })
          return (
            <div key={teamID} className="contents">
              <span className="truncate py-1 text-sm text-slate-300">{teamName}</span>
              {targets.map(([targetID]) => {
                const item = byKey.get(`${teamID}:${targetID}`)
                if (!item) {
                  return <span key={targetID} className="h-14 rounded bg-slate-800/40" />
                }
                const check = checks[item.id]
                const checkLabel = check ? checkLabels[check.status] ?? check.status : '未检查'
                return (
                  <div key={targetID} className="space-y-1 rounded border border-white/10 p-1">
                    <span
                      data-testid={`cell-${teamID}-${targetID}`}
                      aria-label={`${teamName} / ${item.target_name}: ${item.status} / ${checkLabel}`}
                      title={`${teamName} / ${item.target_name}: ${item.status} / ${checkLabel}`}
                      className={`block h-6 rounded ${tone[item.status] ?? 'bg-slate-700'} ${check ? checkTone[check.status] ?? '' : ''}`}
                    />
                    {canReset ? (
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
              <div className="space-y-1 rounded border border-white/10 p-1 font-mono text-xs leading-tight text-slate-300">
                {sshBoxes.length === 0 ? (
                  <span className="text-slate-500">—</span>
                ) : (
                  sshBoxes.map((entry) => (
                    <div key={entry.id} className="space-y-1">
                      <div className="flex items-center justify-between gap-1">
                        <p
                          className="truncate"
                          title={`${entry.targetName}: ${entry.ssh.username}@${entry.ssh.host}:${entry.ssh.port}`}
                        >
                          {entry.targetName} {entry.ssh.username}@{entry.ssh.host}:{entry.ssh.port}
                        </p>
                        <CopyButton
                          text={`ssh ${entry.ssh.username}@${entry.ssh.host} -p ${entry.ssh.port}`}
                          label={`复制 ${entry.targetName} SSH 命令`}
                        />
                      </div>
                      <div className="flex items-center justify-between gap-1">
                        <p className="break-all text-slate-400">密码 {entry.ssh.password}</p>
                        <CopyButton
                          text={entry.ssh.password}
                          label={`复制 ${entry.targetName} SSH 密码`}
                        />
                      </div>
                    </div>
                  ))
                )}
              </div>
            </div>
          )
        })}
      </div>
      {boxes.length === 0 && emptyMessage ? <p className="text-sm text-slate-500">{emptyMessage}</p> : null}
    </div>
  )
}
