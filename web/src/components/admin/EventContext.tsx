import { createContext, useContext, type ReactNode } from 'react'
import type { EventRole } from '@/lib/eventRole'
import type { Event } from '@/lib/types'

export type EventContextValue = {
  event: Event
  role: EventRole
  roleLoading: boolean
  canWrite: boolean
  canManageEvent: boolean
  canManageStaff: boolean
}

const EventContext = createContext<EventContextValue | null>(null)

export function EventProvider({ value, children }: { value: EventContextValue; children: ReactNode }) {
  return <EventContext.Provider value={value}>{children}</EventContext.Provider>
}

export function useEventContext(): EventContextValue {
  const value = useContext(EventContext)
  if (!value) throw new Error('useEventContext must be used inside EventLayout')
  return value
}
