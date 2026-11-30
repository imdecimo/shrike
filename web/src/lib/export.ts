import { apiText } from './api'

export const exportApi = {
  scores: (eventId: number) => apiText(`/admin/events/${eventId}/export/scores.csv`),
  submissions: (eventId: number) => apiText(`/admin/events/${eventId}/export/submissions.csv`),
  audit: (eventId: number) => apiText(`/admin/events/${eventId}/export/audit.csv`),
}
