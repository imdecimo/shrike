import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { ApiError } from '@/lib/api'
import { eventsApi } from '@/lib/events'
import type { Event } from '@/lib/types'
import { EventForm, type EventFormPayload } from './EventForm'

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

function UpdateError({ error }: { error: unknown }) {
  if (!error) return null
  if (!(error instanceof ApiError)) {
    return <p className="text-sm text-red-400">保存失败，请稍后重试。</p>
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

export function EventSettings({
  event,
  editable = true,
  loading = false,
}: {
  event: Event
  editable?: boolean
  loading?: boolean
}) {
  const queryClient = useQueryClient()
  const updateEvent = useMutation({
    mutationFn: (payload: EventFormPayload) => eventsApi.update(event.id, payload),
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['event', event.id] }),
        queryClient.invalidateQueries({ queryKey: ['admin-events'] }),
      ])
    },
  })

  if (event.status !== 'draft') {
    return (
      <Card>
        <CardHeader>
          <CardTitle>赛事设置</CardTitle>
        </CardHeader>
        <CardContent>
          <p className="text-sm text-slate-400">
            赛事当前不是草稿状态，设置已锁定。只有草稿状态可以修改赛事配置；如需调整，请先通过生命周期操作返回草稿。
          </p>
        </CardContent>
      </Card>
    )
  }

  if (!editable) {
    return (
      <Card>
        <CardHeader>
          <CardTitle>赛事设置</CardTitle>
        </CardHeader>
        <CardContent>
          <p className="text-sm text-slate-400">
            {loading
              ? '正在确认当前账号权限…'
              : '当前为只读视图，裁判无法修改赛事设置。如需调整配置，请联系平台管理员或该赛事的管理员（admin）。'}
          </p>
        </CardContent>
      </Card>
    )
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>赛事设置</CardTitle>
        <CardDescription>保存后立即生效，仅在草稿状态可修改。</CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        <UpdateError error={updateEvent.error} />
        <EventForm
          key={event.id}
          initial={event}
          submitting={updateEvent.isPending}
          onSubmit={async (payload) => {
            await updateEvent.mutateAsync(payload)
          }}
        />
      </CardContent>
    </Card>
  )
}
