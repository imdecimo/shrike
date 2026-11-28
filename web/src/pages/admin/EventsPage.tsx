import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { useState } from 'react'
import { Badge, type BadgeVariant } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { ApiError } from '@/lib/api'
import { useMe } from '@/lib/auth'
import { eventsApi } from '@/lib/events'
import type { Event, EventStatus } from '@/lib/types'
import { EventForm } from './EventForm'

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

const registrationMeta: Record<Event['registration_mode'], string> = {
  closed: '关闭报名',
  invite: '邀请制',
  open_approval: '开放报名（审核）',
}

const fieldLabels: Record<string, string> = {
  name: '赛事名称',
  description: '赛事描述',
  registration_mode: '报名模式',
  start_at: '开始时间',
  end_at: '结束时间',
  round_duration_seconds: '回合时长',
  rules: '计分规则',
  flag_format: 'Flag 格式',
  public_scoreboard: '公开排行榜',
}

function formatStart(iso: string | null): string {
  if (!iso) return '未设置'
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return iso
  return date.toLocaleString('zh-CN', { dateStyle: 'medium', timeStyle: 'short' })
}

function statusMetaFor(status: EventStatus): { label: string; variant: BadgeVariant } {
  return statusMeta[status] ?? { label: status, variant: 'muted' }
}

function SubmitError({ error }: { error: unknown }) {
  if (!error) return null
  if (!(error instanceof ApiError)) {
    return <p className="text-sm text-red-400">操作失败，请稍后重试。</p>
  }
  return (
    <div className="space-y-1 text-sm text-red-400">
      <p>{error.message}</p>
      {error.fields && error.fields.length > 0 ? (
        <ul className="list-disc pl-5 text-xs">
          {error.fields.map((field, index) => (
            <li key={`${field.field}-${index}`}>
              {fieldLabels[field.field] ?? field.field}：{field.message}
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  )
}

export function EventsPage() {
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const [showCreate, setShowCreate] = useState(false)
  const meQuery = useMe()
  const isPlatformAdmin = meQuery.data?.user.role === 'platform_admin'
  const eventsQuery = useQuery({ queryKey: ['admin-events'], queryFn: eventsApi.list, retry: false })
  const createEvent = useMutation({
    mutationFn: eventsApi.create,
    onSuccess: async (created) => {
      setShowCreate(false)
      await queryClient.invalidateQueries({ queryKey: ['admin-events'] })
      await navigate({
        to: '/admin/events/$eventId',
        params: { eventId: String(created.id) },
      })
    },
  })

  if (eventsQuery.isLoading) {
    return (
      <section className="space-y-4">
        <h1 className="text-2xl font-semibold">赛事</h1>
        <p className="text-sm text-slate-400">正在加载赛事…</p>
        {[0, 1, 2].map((index) => (
          <div key={index} className="h-10 animate-pulse rounded-lg bg-white/5" />
        ))}
      </section>
    )
  }

  if (eventsQuery.isError) {
    const error = eventsQuery.error
    const message =
      error instanceof ApiError && error.status === 403
        ? '需要平台管理员权限才能管理赛事。'
        : error instanceof ApiError
          ? error.message
          : '加载赛事失败，请稍后重试。'
    return (
      <section className="space-y-4">
        <h1 className="text-2xl font-semibold">赛事</h1>
        <div className="rounded-xl border border-red-400/20 bg-red-400/5 p-4">
          <p className="text-sm text-red-400">{message}</p>
        </div>
        <Button variant="outline" onClick={() => void eventsQuery.refetch()}>
          重试
        </Button>
      </section>
    )
  }

  const events = eventsQuery.data?.events ?? []

  return (
    <section className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-2xl font-semibold">赛事</h1>
          <p className="mt-1 text-sm text-slate-400">管理所有赛事，创建后可进入详情配置靶机与队伍。</p>
        </div>
        {isPlatformAdmin ? (
          <Button onClick={() => setShowCreate((visible) => !visible)}>
            {showCreate ? '收起' : '新建赛事'}
          </Button>
        ) : null}
      </div>

      {!meQuery.isPending && !isPlatformAdmin ? (
        <div className="rounded-xl border border-white/10 bg-white/5 p-4">
          <p className="text-sm text-slate-300">
            当前为只读视图：只有平台管理员可以新建或删除赛事，这里只列出您作为 Staff 参与的赛事。
          </p>
        </div>
      ) : null}

      {isPlatformAdmin && showCreate ? (
        <Card>
          <CardHeader>
            <CardTitle>新建赛事</CardTitle>
          </CardHeader>
          <CardContent className="space-y-4">
            <SubmitError error={createEvent.error} />
            <EventForm
              submitting={createEvent.isPending}
              onSubmit={async (payload) => {
                await createEvent.mutateAsync(payload)
              }}
            />
          </CardContent>
        </Card>
      ) : null}

      <div className="rounded-xl border border-white/10 bg-slate-900/60">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>名称</TableHead>
              <TableHead>状态</TableHead>
              <TableHead>报名模式</TableHead>
              <TableHead>回合时长</TableHead>
              <TableHead>开始时间</TableHead>
              <TableHead className="text-right">操作</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {events.length === 0 ? (
              <TableRow>
                <TableCell colSpan={6} className="py-8 text-center text-sm text-slate-400">
                  还没有赛事。
                </TableCell>
              </TableRow>
            ) : (
              events.map((event) => {
                const status = statusMetaFor(event.status)
                return (
                  <TableRow key={event.id}>
                    <TableCell className="font-medium text-slate-100">{event.name}</TableCell>
                    <TableCell>
                      <Badge variant={status.variant}>{status.label}</Badge>
                    </TableCell>
                    <TableCell>{registrationMeta[event.registration_mode]}</TableCell>
                    <TableCell>{event.round_duration_seconds} 秒</TableCell>
                    <TableCell className="text-slate-300">{formatStart(event.start_at)}</TableCell>
                    <TableCell className="text-right">
                      <Link
                        to="/admin/events/$eventId"
                        params={{ eventId: String(event.id) }}
                        className="text-cyan-300 hover:underline"
                      >
                        查看
                      </Link>
                    </TableCell>
                  </TableRow>
                )
              })
            )}
          </TableBody>
        </Table>
      </div>
    </section>
  )
}
