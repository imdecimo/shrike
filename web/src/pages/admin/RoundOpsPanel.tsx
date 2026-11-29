import { useMemo, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Select } from '@/components/ui/select'
import type { AdjustmentView, EventAction, EventStatus, RoundView, Team } from '@/lib/types'

const roundStatusLabels: Record<RoundView['status'], string> = {
  scheduled: '未开始',
  running: '进行中',
  settling: '结算中',
  settled: '已结算',
  aborted: '已中止',
}

export function RoundOpsPanel({
  eventStatus,
  rounds,
  teams,
  adjustments,
  canOperate,
  canFinish,
  pending,
  onTransition,
  onRecompute,
  onAdjust,
}: {
  eventStatus: EventStatus
  rounds: RoundView[]
  teams: Team[]
  adjustments: AdjustmentView[]
  canOperate: boolean
  canFinish: boolean
  pending: boolean
  onTransition: (action: EventAction) => void
  onRecompute: (seq: number) => void
  onAdjust: (input: { team_id: number; points: number; reason: string }) => void | Promise<void>
}) {
  const [teamID, setTeamID] = useState('')
  const [points, setPoints] = useState('')
  const [reason, setReason] = useState('')

  const focused = useMemo(() => {
    const ordered = [...rounds].sort((a, b) => a.seq - b.seq)
    return ordered.filter((r) => r.status === 'running' || r.status === 'settling' || r.status === 'settled').at(-1)
  }, [rounds])
  const recomputeSeq = useMemo(() => {
    const settled = rounds.filter((r) => r.status === 'settled').sort((a, b) => a.seq - b.seq)
    return settled.length > 0 ? settled[0].seq : 0
  }, [rounds])
  const teamName = useMemo(() => new Map(teams.map((t) => [t.id, t.name])), [teams])
  const focusedRoundID = focused?.id ?? 0

  const live = eventStatus === 'running' || eventStatus === 'paused'
  const canRecompute = eventStatus === 'paused' || eventStatus === 'finished'

  return (
    <Card>
      <CardHeader><CardTitle>回合与比分</CardTitle></CardHeader>
      <CardContent className="space-y-4">
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-sm text-slate-300">
            {focused
              ? `当前第 ${focused.seq} 回合 · ${roundStatusLabels[focused.status] ?? focused.status}`
              : '暂无回合'}
          </span>
          {canOperate ? (
            <>
              {eventStatus === 'running' ? (
                <Button variant="outline" size="sm" disabled={pending} onClick={() => onTransition('pause')}>
                  暂停
                </Button>
              ) : null}
              {eventStatus === 'paused' ? (
                <Button variant="outline" size="sm" disabled={pending} onClick={() => onTransition('resume')}>
                  继续
                </Button>
              ) : null}
              {live && canFinish ? (
                <Button variant="destructive" size="sm" disabled={pending} onClick={() => onTransition('finish')}>
                  结束
                </Button>
              ) : null}
              {recomputeSeq > 0 && canRecompute ? (
                <Button
                  variant="outline"
                  size="sm"
                  disabled={pending}
                  onClick={() => onRecompute(recomputeSeq)}
                >
                  重算第 {recomputeSeq} 回合起
                </Button>
              ) : null}
            </>
          ) : null}
        </div>

        {canOperate ? (
          <div className="space-y-3 rounded-lg border border-white/10 p-3">
            <div className="grid gap-2 sm:grid-cols-3">
              <div className="space-y-1">
                <Label htmlFor="adjust-team">队伍</Label>
                <Select id="adjust-team" value={teamID} onChange={(e) => setTeamID(e.target.value)}>
                  <option value="">选择队伍</option>
                  {teams.map((team) => (
                    <option key={team.id} value={team.id}>{team.name}</option>
                  ))}
                </Select>
              </div>
              <div className="space-y-1">
                <Label htmlFor="adjust-points">分值</Label>
                <Input id="adjust-points" type="number" value={points} onChange={(e) => setPoints(e.target.value)} />
              </div>
              <div className="space-y-1">
                <Label htmlFor="adjust-reason">原因</Label>
                <Input id="adjust-reason" value={reason} onChange={(e) => setReason(e.target.value)} />
              </div>
            </div>
            <Button
              size="sm"
              disabled={pending || focusedRoundID === 0 || !teamID || !points || !reason.trim()}
              onClick={async () => {
                try {
                  await onAdjust({ team_id: Number(teamID), points: Number(points), reason: reason.trim() })
                } catch {
                  return
                }
                setTeamID('')
                setPoints('')
                setReason('')
              }}
            >
              记录加减分
            </Button>
          </div>
        ) : null}

        {adjustments.length > 0 ? (
          <div className="space-y-1">
            {adjustments.map((item) => (
              <div key={item.id} className="flex items-center justify-between text-sm">
                <span>{teamName.get(item.team_id) ?? `#${item.team_id}`} · {item.reason}</span>
                <span className="font-mono">{item.points > 0 ? `+${item.points}` : item.points}</span>
              </div>
            ))}
          </div>
        ) : (
          <p className="text-sm text-slate-500">当前回合没有加减分。</p>
        )}
      </CardContent>
    </Card>
  )
}
