import type { ReactNode } from 'react'
import { useEventContext } from '@/components/admin/EventContext'
import type { Event } from '@/lib/types'

const registrationLabels: Record<Event['registration_mode'], string> = {
  closed: '关闭报名',
  invite: '邀请制',
  open_approval: '开放报名（审核）',
}

function formatTime(iso: string | null): string {
  if (!iso) return '未设置'
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return iso
  return date.toLocaleString('zh-CN', { dateStyle: 'medium', timeStyle: 'short' })
}

function SummaryItem({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div>
      <dt className="text-xs text-slate-500">{label}</dt>
      <dd className="mt-1 text-sm text-slate-200">{children}</dd>
    </div>
  )
}

export function EventOverviewPage() {
  const { event } = useEventContext()

  return (
    <section className="space-y-4">
      <h2 className="text-lg font-semibold">概览</h2>
      <div className="rounded-xl border border-white/10 bg-slate-900/60 p-6">
        <dl className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          <SummaryItem label="报名模式">
            {registrationLabels[event.registration_mode]}
          </SummaryItem>
          <SummaryItem label="开始时间">{formatTime(event.start_at)}</SummaryItem>
          <SummaryItem label="结束时间">{formatTime(event.end_at)}</SummaryItem>
          <SummaryItem label="回合时长">{event.round_duration_seconds} 秒</SummaryItem>
          <SummaryItem label="Flag 格式">{event.flag_format}</SummaryItem>
          <SummaryItem label="公开排行榜">{event.public_scoreboard ? '公开' : '不公开'}</SummaryItem>
        </dl>
        <div className="mt-6 border-t border-white/10 pt-4">
          <p className="text-xs text-slate-500">赛事描述</p>
          <p className="mt-1 text-sm whitespace-pre-wrap text-slate-300">
            {event.description || '暂无描述。'}
          </p>
        </div>
      </div>
    </section>
  )
}
