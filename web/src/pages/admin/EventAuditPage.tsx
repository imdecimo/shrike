import { useEventContext } from '@/components/admin/EventContext'
import { AuditPanel } from './AuditPanel'

export function EventAuditPage() {
  const { event } = useEventContext()

  return (
    <section className="space-y-4">
      <AuditPanel eventId={event.id} />
    </section>
  )
}
