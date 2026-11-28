import { api } from './api'
import type { StaffMember } from './types'

export const staffApi = {
  list: (eventId: number) => api<{ staff: StaffMember[] }>(`/admin/events/${eventId}/staff`),
  add: (eventId: number, username: string, role: 'admin' | 'referee') =>
    api<StaffMember>(`/admin/events/${eventId}/staff`, {
      method: 'POST', body: JSON.stringify({ username, role }),
    }),
  remove: (eventId: number, userId: number) =>
    api<{ status: string }>(`/admin/events/${eventId}/staff/${userId}`, { method: 'DELETE' }),
}
