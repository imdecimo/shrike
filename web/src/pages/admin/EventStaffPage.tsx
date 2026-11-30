import { useEventContext } from '@/components/admin/EventContext'
import { StaffPanel } from './StaffPanel'

export function EventStaffPage() {
  const { event } = useEventContext()

  return (
    <section className="space-y-4">
      <StaffPanel eventId={event.id} />
    </section>
  )
}
