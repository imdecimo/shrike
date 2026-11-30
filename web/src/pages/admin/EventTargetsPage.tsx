import { useEventContext } from '@/components/admin/EventContext'
import { TargetsPanel } from './TargetsPanel'

export function EventTargetsPage() {
  const { event, roleLoading, canManageEvent } = useEventContext()

  return (
    <section className="space-y-4">
      <h2 className="text-lg font-semibold">题目·靶机</h2>
      <TargetsPanel
        eventId={event.id}
        editable={canManageEvent && event.status === 'draft'}
        readOnlyNotice={
          canManageEvent
            ? undefined
            : roleLoading
              ? '正在确认当前账号权限…'
              : '当前为只读视图，裁判无法新增、编辑或删除靶机。'
        }
      />
    </section>
  )
}
