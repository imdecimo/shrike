import { useEffect, useReducer, useRef } from 'react'
import { useParams } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { consoleApi } from '@/lib/console'
import { eventsApi } from '@/lib/events'
import { useEventRole } from '@/lib/eventRole'
import { connectRealtime, wsURL } from '@/lib/realtime'
import { teamsApi } from '@/lib/teams'
import type { EventAction, EventStatus, GameboxView, RealtimeTopic } from '@/lib/types'
import { RoundClock } from '@/pages/screen/RoundClock'
import { applyMessage, initialScreenState } from '@/pages/screen/state'
import { AlertsPanel } from './AlertsPanel'
import { BulletinPanel } from './BulletinPanel'
import { InstanceMatrix } from './InstanceMatrix'
import { RoundOpsPanel } from './RoundOpsPanel'

const staffTopics: RealtimeTopic[] = ['scoreboard', 'gameboxes', 'submissions', 'bulletins', 'round']

const eventStatusLabels: Record<EventStatus, string> = {
  draft: '草稿',
  preflight: '预检中',
  registration: '报名中',
  ready: '就绪',
  running: '进行中',
  paused: '已暂停',
  finished: '已结束',
  archived: '已归档',
}

function eventStatusLabel(status: EventStatus): string {
  return eventStatusLabels[status] ?? status
}

function mutationError(error: unknown): string | null {
  if (!error) return null
  return error instanceof Error ? error.message : '操作失败'
}

export function EventLivePage() {
  const { eventId } = useParams({ from: '/admin/events/$eventId/live' })
  const id = Number(eventId)
  const role = useEventRole(id)
  const canOperate = role.role !== 'none'
  const canAdmin = role.role === 'platform_admin' || role.role === 'admin'
  const [state, dispatch] = useReducer(applyMessage, initialScreenState)

  const overview = useQuery({
    queryKey: ['console-overview', id],
    queryFn: () => consoleApi.overview(id),
    enabled: id > 0 && !role.isLoading && role.role !== 'none',
    refetchInterval: 5000,
    retry: false,
  })

  const queryClient = useQueryClient()
  // Fallback for the header and round operations when the overview poll fails:
  // the matrix and rounds stay usable without it.
  const eventQuery = useQuery({
    queryKey: ['event', id],
    queryFn: () => eventsApi.get(id),
    enabled: id > 0 && !role.isLoading && role.role !== 'none',
    retry: false,
  })
  const boxesQuery = useQuery({
    queryKey: ['console-gameboxes', id],
    queryFn: () => consoleApi.gameboxes(id),
    enabled: id > 0 && !role.isLoading && role.role !== 'none',
    refetchInterval: 10_000,
    retry: false,
  })
  const refreshInstances = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ['console-gameboxes', id] }),
      queryClient.invalidateQueries({ queryKey: ['console-overview', id] }),
    ])
  }
  const reset = useMutation({ mutationFn: (gameboxId: number) => consoleApi.reset(gameboxId), onSuccess: refreshInstances })
  const reconcile = useMutation({ mutationFn: () => consoleApi.reconcile(id), onSuccess: refreshInstances })
  const provision = useMutation({ mutationFn: () => consoleApi.provision(id), onSuccess: refreshInstances })

  const roundsQuery = useQuery({
    queryKey: ['console-rounds', id],
    queryFn: () => consoleApi.rounds(id),
    enabled: id > 0 && !role.isLoading && role.role !== 'none',
    refetchInterval: 10_000,
    retry: false,
  })
  const teamsQuery = useQuery({
    queryKey: ['teams', id],
    queryFn: () => teamsApi.list(id),
    enabled: id > 0 && !role.isLoading && role.role !== 'none',
    retry: false,
  })
  const focusedRound = (() => {
    const rounds = roundsQuery.data?.rounds ?? []
    const ordered = [...rounds].sort((a, b) => a.seq - b.seq)
    return ordered.filter((r) => r.status === 'running' || r.status === 'settling' || r.status === 'settled').at(-1)
  })()
  const focusedSeq = focusedRound?.seq ?? 0
  const focusedRoundID = focusedRound?.id ?? 0
  const adjustmentsQuery = useQuery({
    queryKey: ['console-adjustments', id, focusedSeq],
    queryFn: () => consoleApi.adjustments(id, focusedSeq),
    enabled: id > 0 && focusedSeq > 0,
    retry: false,
  })

  const refreshRounds = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ['console-rounds', id] }),
      queryClient.invalidateQueries({ queryKey: ['console-adjustments', id] }),
      queryClient.invalidateQueries({ queryKey: ['console-overview', id] }),
    ])
  }
  const transition = useMutation({
    mutationFn: (action: EventAction) => eventsApi.transition(id, action),
    onSuccess: refreshRounds,
  })
  const adjust = useMutation({
    mutationFn: (input: { team_id: number; points: number; reason: string }) =>
      consoleApi.createAdjustment({
        event_id: id,
        team_id: input.team_id,
        round_id: focusedRoundID,
        points: input.points,
        reason: input.reason,
      }),
    onSuccess: refreshRounds,
  })
  const recompute = useMutation({
    mutationFn: (seq: number) => consoleApi.recompute(id, seq),
    onSuccess: async () => {
      await refreshRounds()
      adjust.reset()
    },
  })

  const bulletinsQuery = useQuery({
    queryKey: ['console-bulletins', id],
    queryFn: () => consoleApi.bulletins(id),
    enabled: id > 0 && !role.isLoading && role.role !== 'none',
    retry: false,
  })
  const refreshBulletins = async () => {
    await queryClient.invalidateQueries({ queryKey: ['console-bulletins', id] })
  }
  const createBulletin = useMutation({
    mutationFn: (input: { title: string; body: string; severity: 'info' | 'warning' | 'critical'; published: boolean }) =>
      consoleApi.createBulletin(id, input),
    onSuccess: refreshBulletins,
  })
  const updateBulletin = useMutation({
    mutationFn: ({ id: bulletinId, ...input }: { id: number; title: string; body: string; severity: 'info' | 'warning' | 'critical' }) =>
      consoleApi.updateBulletin(id, bulletinId, input),
    onSuccess: refreshBulletins,
  })
  const publishBulletin = useMutation({
    mutationFn: (bulletinId: number) => consoleApi.publishBulletin(id, bulletinId),
    onSuccess: refreshBulletins,
  })
  const deleteBulletin = useMutation({
    mutationFn: (bulletinId: number) => consoleApi.deleteBulletin(id, bulletinId),
    onSuccess: refreshBulletins,
  })

  const handleReset = (gameboxId: number) => {
    if (!window.confirm('确定重置该实例吗？容器会被重建，端口可能变化。')) return
    reset.mutate(gameboxId)
  }

  const handleRecompute = (seq: number) => {
    if (!window.confirm(`从第 ${seq} 回合起重算全部已结算回合？`)) return
    recompute.mutate(seq)
  }

  const previousRoundID = useRef(state.round.round?.id ?? 0)
  useEffect(() => {
    const roundID = state.round.round?.id ?? 0
    if (previousRoundID.current === roundID) return
    previousRoundID.current = roundID
    if (id <= 0 || role.role === 'none') return
    void queryClient.invalidateQueries({ queryKey: ['console-rounds', id] })
    void queryClient.invalidateQueries({ queryKey: ['console-adjustments', id] })
  }, [id, queryClient, role.role, state.round.round?.id])

  useEffect(() => {
    if (id <= 0 || role.isLoading || role.role === 'none') return
    const client = connectRealtime({
      url: wsURL(id, staffTopics),
      onMessage: (msg) => dispatch(msg),
    })
    return () => client.close()
  }, [id, role.isLoading, role.role])

  if (role.isLoading) {
    return <p className="text-slate-400">正在确认权限…</p>
  }
  if (role.role === 'none') {
    return (
      <section className="space-y-3">
        <h1 className="text-2xl font-semibold">无权访问</h1>
        <p className="text-sm text-slate-400">只有平台管理员或该赛事的 Staff 可以打开实时运维台。</p>
      </section>
    )
  }

  const data = overview.data?.overview
  const eventStatus = data?.event_status ?? eventQuery.data?.status
  const canRecompute = eventStatus === 'paused' || eventStatus === 'finished'
  // The matrix is the union of the HTTP snapshot and the live socket: a box
  // known only from the socket still gets a cell instead of vanishing.
  const httpBoxes = boxesQuery.data?.gameboxes ?? []
  const matrixBoxes: GameboxView[] = [
    ...httpBoxes.map((box) => {
      const live = state.gameboxes[box.id]
      return live ? { ...box, status: live.status } : box
    }),
    ...Object.values(state.gameboxes)
      .filter((live) => !httpBoxes.some((box) => box.id === live.id))
      .map((live) => ({
        id: live.id,
        event_id: id,
        team_id: live.team_id,
        team_name: live.team_name,
        target_id: live.target_id,
        target_name: live.target_name,
        internal_port: 0,
        status: live.status,
        created_at: '',
        updated_at: '',
      })),
  ]
  return (
    <section className="space-y-5">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold">实时运维台</h1>
          <p className="mt-1 text-sm text-slate-400">
            赛事 #{id}
            {eventStatus ? ` · ${eventStatusLabel(eventStatus)}` : ''}
            {role.role === 'referee' ? ' · 裁判' : canAdmin ? ' · 管理员' : ''}
          </p>
        </div>
        {canOperate ? (
          <Badge variant="warning">{role.role === 'referee' ? '裁判' : '管理员'}</Badge>
        ) : null}
      </header>

      {overview.isError ? (
        <Card>
          <CardContent className="flex flex-wrap items-center justify-between gap-3 pt-6">
            <p className="text-sm text-red-400">{mutationError(overview.error)}</p>
            <Button
              variant="outline"
              size="sm"
              disabled={overview.isFetching}
              onClick={() => void overview.refetch()}
            >
              重试
            </Button>
          </CardContent>
        </Card>
      ) : null}

      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <Card><CardHeader><CardTitle className="text-sm text-slate-400">靶机运行</CardTitle></CardHeader>
          <CardContent className="text-2xl font-semibold">
            {data ? `${data.gameboxes.running} / ${data.gameboxes.total}` : '—'}
          </CardContent>
        </Card>
        <Card><CardHeader><CardTitle className="text-sm text-slate-400">检查正常</CardTitle></CardHeader>
          <CardContent className="text-2xl font-semibold">
            {data ? `${data.checks.ok} / ${data.checks.total}` : '—'}
          </CardContent>
        </Card>
        <Card><CardHeader><CardTitle className="text-sm text-slate-400">有效提交</CardTitle></CardHeader>
          <CardContent className="text-2xl font-semibold">{data ? data.submissions.total : '—'}</CardContent>
        </Card>
        <Card><CardHeader><CardTitle className="text-sm text-slate-400">最近 1 分钟</CardTitle></CardHeader>
          <CardContent className="text-2xl font-semibold">{data ? data.submissions.last_minute : '—'}</CardContent>
        </Card>
      </div>

      <Card>
        <CardHeader className="gap-3 sm:flex-row sm:items-center sm:justify-between">
          <CardTitle>实例矩阵</CardTitle>
          {canAdmin ? (
            <div className="flex flex-wrap gap-2">
              <Button variant="outline" size="sm" disabled={reconcile.isPending} onClick={() => reconcile.mutate()}>
                {reconcile.isPending ? '对账中…' : '对账'}
              </Button>
              <Button variant="outline" size="sm" disabled={provision.isPending} onClick={() => provision.mutate()}>
                {provision.isPending ? '排队中…' : '拉起缺失实例'}
              </Button>
            </div>
          ) : null}
        </CardHeader>
        <CardContent>
          {boxesQuery.isError ? (
            <div className="mb-2 flex flex-wrap items-center justify-between gap-3">
              <p className="text-sm text-red-400">{mutationError(boxesQuery.error)}</p>
              <Button
                variant="outline"
                size="sm"
                disabled={boxesQuery.isFetching}
                onClick={() => void boxesQuery.refetch()}
              >
                重试
              </Button>
            </div>
          ) : null}
          <InstanceMatrix
            boxes={matrixBoxes}
            checks={state.checks}
            emptyMessage={boxesQuery.isError ? null : '还没有实例。'}
            canReset={canOperate}
            pendingId={reset.isPending ? reset.variables ?? null : null}
            onReset={handleReset}
          />
          {mutationError(reset.error) ? <p className="mt-2 text-sm text-red-400">{mutationError(reset.error)}</p> : null}
          {mutationError(reconcile.error) ? <p className="mt-2 text-sm text-red-400">{mutationError(reconcile.error)}</p> : null}
          {mutationError(provision.error) ? <p className="mt-2 text-sm text-red-400">{mutationError(provision.error)}</p> : null}
        </CardContent>
      </Card>

      <div className="grid gap-4 lg:grid-cols-2">
        <RoundClock round={state.round.round} eventStatus={state.round.event_status} />
        <Card>
          <CardHeader><CardTitle>实时排名</CardTitle></CardHeader>
          <CardContent>
            {state.scoreboard.scores.slice(0, 5).map((row) => (
              <div key={row.team_id} className="flex items-center justify-between border-t border-white/5 py-2 text-sm">
                <span>{row.rank}. {row.team_name}</span>
                <span className="font-mono">{row.live_total}</span>
              </div>
            ))}
            {state.scoreboard.scores.length === 0 ? (
              <p className="text-sm text-slate-500">等待实时分数</p>
            ) : null}
          </CardContent>
        </Card>
      </div>

      {eventStatus ? (
        <div className="space-y-2">
          <RoundOpsPanel
            eventStatus={eventStatus}
            rounds={roundsQuery.data?.rounds ?? []}
            teams={teamsQuery.data?.teams ?? []}
            adjustments={adjustmentsQuery.data?.adjustments ?? []}
            canOperate={canOperate}
            canFinish={canAdmin}
            pending={transition.isPending || recompute.isPending || adjust.isPending}
            onTransition={(action) => {
              if (action === 'finish' && !window.confirm('确定结束比赛吗？')) return
              transition.mutate(action)
            }}
            onRecompute={handleRecompute}
            onAdjust={async (input) => {
              if (focusedRoundID === 0) return
              adjust.reset()
              await adjust.mutateAsync(input)
            }}
          />
          {adjust.data?.recompute_required ? (
            <div className="flex flex-wrap items-center gap-2 text-sm text-amber-300">
              <span>该回合已结算，需要重算后分数才会更新。</span>
              {canRecompute ? (
                <Button variant="outline" size="sm" disabled={recompute.isPending} onClick={() => handleRecompute(focusedSeq)}>
                  立即重算
                </Button>
              ) : (
                <span>当前回合进行中，暂停后可重算。</span>
              )}
            </div>
          ) : null}
          {mutationError(transition.error) ? (
            <p className="text-sm text-red-400">{mutationError(transition.error)}</p>
          ) : null}
          {mutationError(recompute.error) ? (
            <p className="text-sm text-red-400">{mutationError(recompute.error)}</p>
          ) : null}
          {mutationError(adjust.error) ? (
            <p className="text-sm text-red-400">{mutationError(adjust.error)}</p>
          ) : null}
        </div>
      ) : null}

      <AlertsPanel eventId={id} />

      <div className="space-y-2">
        <BulletinPanel
          bulletins={bulletinsQuery.data?.bulletins ?? []}
          canWrite={canAdmin}
          pending={createBulletin.isPending || updateBulletin.isPending || publishBulletin.isPending || deleteBulletin.isPending}
          onCreate={async (input) => {
            await createBulletin.mutateAsync(input)
          }}
          onUpdate={async (bulletinId, input) => {
            await updateBulletin.mutateAsync({ id: bulletinId, ...input })
          }}
          onPublish={(bulletinId) => publishBulletin.mutate(bulletinId)}
          onDelete={(bulletinId) => {
            if (window.confirm('确定删除该公告吗？')) deleteBulletin.mutate(bulletinId)
          }}
        />
        {mutationError(createBulletin.error) ? (
          <p className="text-sm text-red-400">{mutationError(createBulletin.error)}</p>
        ) : null}
        {mutationError(updateBulletin.error) ? (
          <p className="text-sm text-red-400">{mutationError(updateBulletin.error)}</p>
        ) : null}
        {mutationError(publishBulletin.error) ? (
          <p className="text-sm text-red-400">{mutationError(publishBulletin.error)}</p>
        ) : null}
        {mutationError(deleteBulletin.error) ? (
          <p className="text-sm text-red-400">{mutationError(deleteBulletin.error)}</p>
        ) : null}
      </div>

      <Card>
        <CardHeader><CardTitle>攻击动态</CardTitle></CardHeader>
        <CardContent className="space-y-1">
          {state.submissions.slice(0, 10).map((item) => (
            <div key={item.id} className="flex items-center justify-between text-sm">
              <span className="truncate">{item.submitter_team_name} → {item.victim_team_name} / {item.target_name}</span>
              <span className="font-mono text-emerald-300">+{item.points}</span>
            </div>
          ))}
          {state.submissions.length === 0 ? (
            <p className="text-sm text-slate-500">暂无提交</p>
          ) : null}
        </CardContent>
      </Card>
    </section>
  )
}
