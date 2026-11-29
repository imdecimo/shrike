import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Link } from '@tanstack/react-router'
import { Badge } from '@/components/ui/badge'
import { Button, buttonVariants } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { ApiError } from '@/lib/api'
import { playerApi } from '@/lib/player'
import type { BatchSubmissionResult, SubmitResult } from '@/lib/types'
import { PlayPageShell } from './PageShell'
import { useRequireLogin } from './useRequireLogin'

function errorText(error: unknown): string {
  if (error instanceof ApiError) return error.message
  return '操作失败，请稍后重试。'
}

export function PlayPage() {
  const me = useRequireLogin()
  const queryClient = useQueryClient()
  const [flag, setFlag] = useState('')
  const [lastResult, setLastResult] = useState<SubmitResult | null>(null)
  const [batchText, setBatchText] = useState('')
  const [batchResults, setBatchResults] = useState<BatchSubmissionResult[]>([])

  const eventQuery = useQuery({ queryKey: ['player-event'], queryFn: playerApi.event, retry: false })
  const teamQuery = useQuery({ queryKey: ['player-team'], queryFn: playerApi.team, retry: false })
  const team = teamQuery.data?.team ?? null
  const approved = team?.status === 'approved'
  const event = eventQuery.data
  const gameboxesQuery = useQuery({
    queryKey: ['player-gameboxes'],
    queryFn: playerApi.gameboxes,
    enabled: Boolean(me.data) && approved,
  })
  const submissionsQuery = useQuery({
    queryKey: ['player-submissions'],
    queryFn: playerApi.submissions,
    enabled: Boolean(me.data) && approved,
  })
  const bulletinsQuery = useQuery({
    queryKey: ['player-bulletins', event?.id],
    queryFn: () => playerApi.bulletins(event!.id),
    enabled: Boolean(event),
  })

  const submit = useMutation({
    mutationFn: () => playerApi.submit(flag.trim()),
    onSuccess: async (result) => {
      setFlag('')
      setLastResult(result)
      await queryClient.invalidateQueries({ queryKey: ['player-submissions'] })
    },
  })
  const batchSubmit = useMutation({
    mutationFn: () =>
      playerApi.submitBatch(
        batchText
          .split('\n')
          .map((line) => line.trim())
          .filter((line) => line.length > 0),
      ),
    onSuccess: async (data) => {
      setBatchResults(data.results)
      setBatchText('')
      await queryClient.invalidateQueries({ queryKey: ['player-submissions'] })
    },
  })
  const resetBox = useMutation({
    mutationFn: (gameboxId: number) => playerApi.selfReset(gameboxId),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['player-gameboxes'] })
    },
  })

  if (me.isLoading || eventQuery.isLoading) {
    return <PlayPageShell title="我的比赛"><p className="text-slate-400">加载中…</p></PlayPageShell>
  }
  if (!event) {
    return (
      <PlayPageShell title="我的比赛">
        <p className="text-slate-400">当前没有可参与的赛事，请等待主办方开放报名。</p>
      </PlayPageShell>
    )
  }

  if (!team) {
    return (
      <PlayPageShell title={event.name} subtitle="报名阶段">
        <Card>
          <CardContent className="space-y-3 pt-6">
            <p className="text-slate-300">你还没有队伍。</p>
            <Link to="/play/team" className={buttonVariants()}>
              先去创建或加入队伍
            </Link>
          </CardContent>
        </Card>
      </PlayPageShell>
    )
  }

  return (
    <PlayPageShell
      title={event.name}
      subtitle={`队伍 ${team.name} · 赛事 ${event.status}${event.end_at ? ` · 截止 ${new Date(event.end_at).toLocaleString('zh-CN')}` : ''}`}
      actions={<Badge variant={approved ? 'success' : 'warning'}>{approved ? '已批准' : '待审核'}</Badge>}
    >
      {bulletinsQuery.data && bulletinsQuery.data.bulletins.length > 0 ? (
        <Card>
          <CardHeader><CardTitle>赛事公告</CardTitle></CardHeader>
          <CardContent className="space-y-2">
            {bulletinsQuery.data.bulletins.slice(0, 3).map((item) => (
              <div key={item.id}>
                <p className="text-sm font-medium">{item.title}</p>
                <p className="text-xs text-slate-400">{item.body}</p>
              </div>
            ))}
          </CardContent>
        </Card>
      ) : null}
      {!approved ? (
        <Card><CardContent className="pt-6 text-sm text-amber-300">队伍尚未通过审核，暂时不能提交 Flag。</CardContent></Card>
      ) : null}

      {approved ? (
        <Card>
          <CardHeader><CardTitle>我的靶机</CardTitle></CardHeader>
          <CardContent className="space-y-3">
            {(gameboxesQuery.data?.gameboxes ?? []).map((box) => (
              <div key={box.id} className="rounded-lg border border-white/10 p-3">
                <div className="flex items-center justify-between gap-3">
                  <span className="font-medium">{box.target_name}</span>
                  <div className="flex items-center gap-2">
                    <Badge variant={box.status === 'running' ? 'success' : 'warning'}>{box.status}</Badge>
                    {event.rules.self_reset === 'cooldown' ? (
                      <Button
                        variant="outline"
                        size="xs"
                        aria-label={`重置我的 ${box.target_name}`}
                        disabled={resetBox.isPending}
                        onClick={() => resetBox.mutate(box.id)}
                      >
                        重置
                      </Button>
                    ) : null}
                  </div>
                </div>
                <p className="mt-1 text-xs text-slate-400">
                  {box.host_port ? `端口 ${box.host_port}` : '等待分配端口'}
                </p>
                {box.flag ? (
                  <p className="mt-2 break-all rounded bg-white/5 px-2 py-1 font-mono text-xs text-cyan-200">
                    {box.flag}
                  </p>
                ) : null}
              </div>
            ))}
            {gameboxesQuery.data?.gameboxes.length === 0 ? (
              <p className="text-sm text-slate-500">靶机尚未就绪。</p>
            ) : null}
            {resetBox.error ? <p className="text-sm text-red-400">{errorText(resetBox.error)}</p> : null}
          </CardContent>
        </Card>
      ) : null}

      {approved ? (
        <Card>
          <CardHeader><CardTitle>提交 Flag</CardTitle></CardHeader>
          <CardContent className="space-y-3">
            <div className="space-y-1">
              <Label htmlFor="submit-flag">提交 Flag</Label>
              <div className="flex gap-2">
                <Input
                  id="submit-flag"
                  value={flag}
                  onChange={(e) => setFlag(e.target.value)}
                  placeholder="flag{...}"
                  autoComplete="off"
                />
                <Button
                  disabled={!flag.trim() || submit.isPending}
                  onClick={() => submit.mutate()}
                >
                  提交
                </Button>
              </div>
            </div>
            {submit.error ? <p className="text-sm text-red-400">{errorText(submit.error)}</p> : null}
            {lastResult ? (
              <p className="text-sm text-emerald-300">
                {lastResult.points > 0
                  ? `得分 +${lastResult.points}（第 ${lastResult.round_seq} 回合）`
                  : `已接受，本回合结束时按 split 规则结算（第 ${lastResult.round_seq} 回合）`}
              </p>
            ) : null}
          </CardContent>
        </Card>
      ) : null}

      {approved ? (
        <Card>
          <CardHeader><CardTitle>批量提交</CardTitle></CardHeader>
          <CardContent className="space-y-2">
            <Label htmlFor="batch-flags">批量提交</Label>
            <Textarea
              id="batch-flags"
              value={batchText}
              onChange={(e) => setBatchText(e.target.value)}
              placeholder="每行一个 Flag"
            />
            <Button
              disabled={!batchText.trim() || batchSubmit.isPending}
              onClick={() => batchSubmit.mutate()}
            >
              批量提交
            </Button>
            {batchSubmit.error ? <p className="text-sm text-red-400">{errorText(batchSubmit.error)}</p> : null}
            {batchResults.length > 0 ? (
              <ul className="space-y-1 text-sm">
                {batchResults.map((result, index) => (
                  <li key={index} className={result.accepted ? 'text-emerald-300' : 'text-red-400'}>
                    第 {index + 1} 行：
                    <span>{result.accepted ? `+${result.points}` : result.message ?? result.code}</span>
                  </li>
                ))}
              </ul>
            ) : null}
          </CardContent>
        </Card>
      ) : null}

      {approved ? (
        <Card>
          <CardHeader><CardTitle>最近提交</CardTitle></CardHeader>
          <CardContent className="space-y-2">
            {(submissionsQuery.data?.submissions ?? []).slice(0, 10).map((item) => (
              <div key={item.id} className="flex items-center justify-between gap-3 text-sm">
                <span className="truncate">
                  第 {item.round_seq} 回合 · {item.target_name} / {item.victim_team_name}
                </span>
                <span className={item.is_valid ? 'font-mono text-emerald-300' : 'font-mono text-slate-500'}>
                  {item.is_valid ? `+${item.points}` : item.reason || '无效'}
                </span>
              </div>
            ))}
            {submissionsQuery.data?.submissions.length === 0 ? (
              <p className="text-sm text-slate-500">还没有提交记录。</p>
            ) : null}
          </CardContent>
        </Card>
      ) : null}
    </PlayPageShell>
  )
}
