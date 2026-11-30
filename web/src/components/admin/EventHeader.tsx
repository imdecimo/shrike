import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { useState } from 'react'
import { Badge, type BadgeVariant } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { ApiError } from '@/lib/api'
import { eventsApi } from '@/lib/events'
import type {
  EventAction,
  EventStatus,
  PreflightReport as PreflightReportData,
} from '@/lib/types'
import { ExportButtons } from '@/pages/admin/ExportButtons'
import { PreflightReport } from '@/pages/admin/PreflightReport'
import { useEventContext } from './EventContext'

const statusMeta: Record<EventStatus, { label: string; variant: BadgeVariant }> = {
  draft: { label: '草稿', variant: 'muted' },
  preflight: { label: '预检中', variant: 'warning' },
  registration: { label: '报名中', variant: 'warning' },
  ready: { label: '就绪', variant: 'success' },
  running: { label: '进行中', variant: 'success' },
  paused: { label: '已暂停', variant: 'warning' },
  finished: { label: '已结束', variant: 'muted' },
  archived: { label: '已归档', variant: 'muted' },
}

function statusMetaFor(status: EventStatus): { label: string; variant: BadgeVariant } {
  return statusMeta[status] ?? { label: status, variant: 'muted' }
}

type ActionItem = { action: EventAction; label: string; danger?: boolean }

const actionsByStatus: Record<EventStatus, ActionItem[]> = {
  draft: [
    { action: 'preflight', label: '运行预检并进入预检态' },
    { action: 'open_registration', label: '开放报名' },
    { action: 'archive', label: '归档', danger: true },
  ],
  preflight: [
    { action: 'open_registration', label: '开放报名' },
    { action: 'ready', label: '进入待开赛' },
    { action: 'revert_draft', label: '返回草稿' },
  ],
  registration: [
    { action: 'ready', label: '冻结阵容' },
    { action: 'revert_draft', label: '返回草稿' },
  ],
  ready: [
    { action: 'start', label: '开始比赛' },
    { action: 'revert_draft', label: '返回草稿' },
  ],
  running: [
    { action: 'pause', label: '暂停' },
    { action: 'finish', label: '结束' },
  ],
  paused: [
    { action: 'resume', label: '继续' },
    { action: 'finish', label: '结束' },
  ],
  finished: [{ action: 'archive', label: '归档' }],
  archived: [],
}

function errorMessage(error: unknown): string {
  if (error instanceof ApiError) return error.message
  return '操作失败，请稍后重试。'
}

function reportFromError(error: unknown): PreflightReportData | undefined {
  if (error instanceof ApiError && error.checks && error.checks.length > 0) {
    return { ok: false, checks: error.checks }
  }
  return undefined
}

export function EventBackLink() {
  return (
    <Link to="/admin/events" className="text-sm text-cyan-300 hover:underline">
      ← 返回赛事列表
    </Link>
  )
}

export function EventHeader() {
  const { event, role, roleLoading, canWrite, canManageStaff } = useEventContext()
  const id = event.id
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const [lifecycle, setLifecycle] = useState<{
    eventId: number
    report?: PreflightReportData
    error: string | null
  }>({ eventId: id, error: null })
  const [deleteState, setDeleteState] = useState<{ eventId: number; error: string | null }>({
    eventId: id,
    error: null,
  })
  // 布局在同一路由内切换赛事时不会卸载，按 event.id 丢弃上一场赛事的报告与错误。
  const report = lifecycle.eventId === id ? lifecycle.report : undefined
  const actionError = lifecycle.eventId === id ? lifecycle.error : null
  const deleteError = deleteState.eventId === id ? deleteState.error : null

  const transitionEvent = useMutation({
    mutationFn: (action: EventAction) => eventsApi.transition(id, action),
    onSuccess: async () => {
      setLifecycle({ eventId: id, error: null })
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['event', id] }),
        queryClient.invalidateQueries({ queryKey: ['admin-events'] }),
      ])
    },
    onError: (error) => {
      setLifecycle({
        eventId: id,
        error: errorMessage(error),
        report: reportFromError(error),
      })
    },
  })

  const preflightEvent = useMutation({
    mutationFn: () => eventsApi.preflight(id),
    onSuccess: (data) => {
      setLifecycle({ eventId: id, error: null, report: data })
    },
    onError: (error) => {
      setLifecycle({
        eventId: id,
        error: errorMessage(error),
        report: reportFromError(error),
      })
    },
  })

  const deleteEvent = useMutation({
    mutationFn: () => eventsApi.remove(id),
    onSuccess: async () => {
      queryClient.removeQueries({ queryKey: ['event', id] })
      await queryClient.invalidateQueries({ queryKey: ['admin-events'] })
      await navigate({ to: '/admin/events' })
    },
    onError: (error) => {
      setDeleteState({ eventId: id, error: errorMessage(error) })
    },
  })

  const status = statusMetaFor(event.status)
  const actions = actionsByStatus[event.status] ?? []
  const deletable = (event.status === 'draft' || event.status === 'archived') && canManageStaff
  const mutating = transitionEvent.isPending || preflightEvent.isPending

  const handleTransition = (action: EventAction) => {
    if (action === 'finish' && !window.confirm('确定结束比赛吗？')) return
    transitionEvent.mutate(action)
  }

  const handleDelete = () => {
    const confirmed = window.confirm(
      `确定要删除赛事「${event.name}」吗？删除后无法恢复。`,
    )
    if (!confirmed) return
    setDeleteState({ eventId: id, error: null })
    deleteEvent.mutate()
  }

  return (
    <div className="space-y-4">
      <EventBackLink />
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="space-y-2">
          <div className="flex flex-wrap items-center gap-3">
            <h1 className="text-2xl font-semibold">{event.name}</h1>
            <Badge variant={status.variant}>{status.label}</Badge>
            <Link
              to="/admin/events/$eventId/ops"
              params={{ eventId: String(event.id) }}
              className="text-sm text-cyan-300 hover:underline"
            >
              进入实时运维台 →
            </Link>
            <ExportButtons eventId={event.id} />
          </div>
          <p className="text-sm text-slate-400">
            赛事 #{event.id} · 创建于{' '}
            {new Date(event.created_at).toLocaleString('zh-CN', {
              dateStyle: 'medium',
              timeStyle: 'short',
            })}
          </p>
          {deleteError ? <p className="text-sm text-red-400">{deleteError}</p> : null}
        </div>
        {deletable ? (
          <Button
            variant="destructive"
            onClick={handleDelete}
            disabled={deleteEvent.isPending}
          >
            {deleteEvent.isPending ? '正在删除…' : '删除赛事'}
          </Button>
        ) : null}
      </div>

      {!roleLoading && role === 'referee' ? (
        <div className="rounded-xl border border-white/10 bg-white/5 p-4">
          <p className="text-sm text-slate-300">
            当前为配置只读视图：裁判不能修改赛事设置或靶机，但可以在实时运维台暂停/恢复、重置、加减分与重算。
          </p>
        </div>
      ) : null}

      <Card>
        <CardHeader className="gap-3 sm:flex-row sm:items-start sm:justify-between">
          <div className="space-y-1">
            <CardTitle>生命周期</CardTitle>
            <CardDescription>
              状态变更会立即生效；预检未通过时不会改变赛事状态。
            </CardDescription>
          </div>
          {canWrite ? (
            <Button
              variant="outline"
              onClick={() => preflightEvent.mutate()}
              disabled={mutating}
            >
              {preflightEvent.isPending ? '正在预检…' : '运行预检'}
            </Button>
          ) : null}
        </CardHeader>
        <CardContent className="space-y-4">
          {canWrite ? (
            <div className="flex flex-wrap gap-2">
              {actions.length === 0 ? (
                <p className="text-sm text-slate-400">已归档的赛事没有可执行的状态操作。</p>
              ) : (
                actions.map((item) => (
                  <Button
                    key={item.action}
                    variant={item.danger ? 'destructive' : 'outline'}
                    disabled={mutating}
                    onClick={() => handleTransition(item.action)}
                  >
                    {item.label}
                  </Button>
                ))
              )}
            </div>
          ) : (
            <p className="text-sm text-slate-400">
              {roleLoading
                ? '正在确认当前账号权限…'
                : '只有平台管理员或该赛事的管理员（admin）可以运行预检或变更赛事状态；裁判可在实时运维台暂停/恢复。'}
            </p>
          )}
          {actionError ? <p className="text-sm text-red-400">{actionError}</p> : null}
          <PreflightReport report={report} />
        </CardContent>
      </Card>
    </div>
  )
}
