import { api } from './api'
import type { Event, EventAction, PreflightReport } from './types'

export const eventsApi = {
  list: () => api<{ events: Event[] }>('/admin/events'),
  get: (id: number) => api<Event>(`/admin/events/${id}`),
  create: (body: unknown) => api<Event>('/admin/events', { method: 'POST', body: JSON.stringify(body) }),
  update: (id: number, body: unknown) => api<Event>(`/admin/events/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  remove: (id: number) => api<void>(`/admin/events/${id}`, { method: 'DELETE' }),
  preflight: (id: number) => api<PreflightReport>(`/admin/events/${id}/preflight`, { method: 'POST' }),
  transition: (id: number, action: EventAction) =>
    api<Event>(`/admin/events/${id}/transition`, { method: 'POST', body: JSON.stringify({ action }) }),
}
