import { useEventContext } from '@/components/admin/EventContext'
import { TeamsPanel } from './TeamsPanel'

export function EventTeamsPage() {
  const { event, canWrite } = useEventContext()

  return (
    <section className="space-y-4">
      <h2 className="text-lg font-semibold">参赛队伍</h2>
      <TeamsPanel key={event.id} eventId={event.id} status={event.status} canManage={canWrite} />
    </section>
  )
}
