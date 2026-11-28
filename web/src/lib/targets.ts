import { api } from './api'
import type { Target } from './types'

export const targetsApi = {
  list: (eventId: number) => api<{ targets: Target[] }>(`/admin/events/${eventId}/targets`),
  create: (eventId: number, body: unknown) =>
    api<Target>(`/admin/events/${eventId}/targets`, { method: 'POST', body: JSON.stringify(body) }),
  update: (eventId: number, id: number, body: unknown) =>
    api<Target>(`/admin/events/${eventId}/targets/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  remove: (eventId: number, id: number) =>
    api<{ id: number }>(`/admin/events/${eventId}/targets/${id}`, { method: 'DELETE' }),
}
