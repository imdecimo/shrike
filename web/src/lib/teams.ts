import { api, apiText } from './api'
import type { Team } from './types'

export const teamsApi = {
  list: (eventId: number) => api<{ teams: Team[] }>(`/admin/events/${eventId}/teams`),
  updateStatus: (eventId: number, teamId: number, status: 'approved' | 'rejected') =>
    api<Team>(`/admin/events/${eventId}/teams/${teamId}`, {
      method: 'PATCH', body: JSON.stringify({ status }),
    }),
  importCsv: (eventId: number, csv: string) =>
    apiText(`/admin/events/${eventId}/teams/import`, {
      method: 'POST',
      headers: { 'Content-Type': 'text/csv' },
      body: csv,
    }),
}
