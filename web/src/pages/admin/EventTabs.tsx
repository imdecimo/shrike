import { useState } from 'react'
import type { ReactNode } from 'react'
import { cn } from '@/lib/utils'
import type { Event } from '@/lib/types'

type TabKey = 'overview' | 'targets' | 'teams' | 'staff' | 'audit'

const tabItems: { key: TabKey; label: string }[] = [
  { key: 'overview', label: '概览' },
  { key: 'targets', label: '靶机' },
  { key: 'teams', label: '队伍' },
  { key: 'staff', label: 'Staff' },
  { key: 'audit', label: '审计' },
]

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

function EventOverview({ event }: { event: Event }) {
  return (
    <div className="rounded-xl border border-white/10 bg-slate-900/60 p-6">
      <dl className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
        <SummaryItem label="报名模式">{registrationLabels[event.registration_mode]}</SummaryItem>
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
  )
}

function PanelPlaceholder({ title, description }: { title: string; description: string }) {
  return (
    <div className="rounded-xl border border-dashed border-white/10 bg-slate-900/40 p-8 text-center">
      <p className="text-sm text-slate-300">{title}</p>
      <p className="mt-1 text-xs text-slate-500">{description}</p>
    </div>
  )
}

type EventTabsProps = {
  event: Event
  settings?: ReactNode
  targetsPanel?: ReactNode
  teamsPanel?: ReactNode
  staffPanel?: ReactNode
  auditPanel?: ReactNode
}

export function EventTabs({
  event,
  settings,
  targetsPanel,
  teamsPanel,
  staffPanel,
  auditPanel,
}: EventTabsProps) {
  const [tabState, setTabState] = useState<{ eventId: number; tab: TabKey }>({
    eventId: event.id,
    tab: 'overview',
  })
  // 详情页在同一条路由内切换赛事时组件不会卸载，这里按 event.id 复位回概览。
  const activeTab: TabKey = tabState.eventId === event.id ? tabState.tab : 'overview'

  const selectTab = (tab: TabKey) => {
    setTabState({ eventId: event.id, tab })
  }

  return (
    <div className="space-y-4">
      <div
        role="tablist"
        aria-label="赛事分区"
        className="flex flex-wrap gap-1 border-b border-white/10"
      >
        {tabItems.map((tab) => (
          <button
            key={tab.key}
            type="button"
            role="tab"
            id={`event-tab-${tab.key}`}
            aria-selected={activeTab === tab.key}
            aria-controls={`event-panel-${tab.key}`}
            onClick={() => selectTab(tab.key)}
            className={cn(
              'border-b-2 px-3 py-2 text-sm transition-colors',
              activeTab === tab.key
                ? 'border-cyan-400 text-cyan-300'
                : 'border-transparent text-slate-400 hover:text-slate-200',
            )}
          >
            {tab.label}
          </button>
        ))}
      </div>

      <div
        role="tabpanel"
        id={`event-panel-${activeTab}`}
        aria-labelledby={`event-tab-${activeTab}`}
        className="space-y-4"
      >
        {activeTab === 'overview' ? (
          <>
            <EventOverview event={event} />
            {settings}
          </>
        ) : null}
        {activeTab === 'targets'
          ? (targetsPanel ?? (
              <PanelPlaceholder
                title="暂无靶机"
                description="靶机配置面板将在后续任务中接入。"
              />
            ))
          : null}
        {activeTab === 'teams'
          ? (teamsPanel ?? (
              <PanelPlaceholder
                title="暂无队伍"
                description="队伍管理面板将在后续任务中接入。"
              />
            ))
          : null}
        {activeTab === 'staff'
          ? (staffPanel ?? (
              <PanelPlaceholder
                title="暂无 Staff"
                description="Staff 管理面板将在后续任务中接入。"
              />
            ))
          : null}
        {activeTab === 'audit'
          ? (auditPanel ?? (
              <PanelPlaceholder
                title="暂无审计记录"
                description="审计日志面板将在后续任务中接入。"
              />
            ))
          : null}
      </div>
    </div>
  )
}
