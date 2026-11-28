import { api } from './api'
import type { Event, PreflightReport } from './types'

export const eventsApi = {
  list: () => api<{ events: Event[] }>('/admin/events'),
  get: (id: number) => api<Event>(`/admin/events/${id}`),
  create: (body: unknown) => api<Event>('/admin/events', { method: 'POST', body: JSON.stringify(body) }),
  update: (id: number, body: unknown) => api<Event>(`/admin/events/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  remove: (id: number) => api<{ id: number }>(`/admin/events/${id}`, { method: 'DELETE' }),
  preflight: (id: number) => api<PreflightReport>(`/admin/events/${id}/preflight`, { method: 'POST' }),
  transition: (id: number, action: string) =>
    api<Event>(`/admin/events/${id}/transition`, { method: 'POST', body: JSON.stringify({ action }) }),
}
