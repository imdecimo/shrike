import { useEventContext } from '@/components/admin/EventContext'
import { EventSettings } from './EventSettings'

export function EventSettingsPage() {
  const { event, roleLoading, canManageEvent } = useEventContext()

  return (
    <section className="space-y-4">
      <EventSettings event={event} editable={canManageEvent} loading={roleLoading} />
    </section>
  )
}
