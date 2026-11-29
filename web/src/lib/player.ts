import { api } from './api'
import type {
  BatchSubmissionResult, BulletinRow, MyGamebox, MySubmission, PlayerEvent,
  ResetResult, SubmitResult, Team, TeamMember,
} from './types'

export const playerApi = {
  event: () => api<PlayerEvent>('/player/event'),
  team: () => api<{ team: Team | null }>('/player/team'),
  createTeam: (eventId: number, name: string, affiliation: string) =>
    api<Team>('/teams', {
      method: 'POST',
      body: JSON.stringify({ event_id: eventId, name, affiliation }),
    }),
  joinTeam: (inviteCode: string) =>
    api<Team>('/teams/join', {
      method: 'POST',
      body: JSON.stringify({ invite_code: inviteCode }),
    }),
  gameboxes: () => api<{ gameboxes: MyGamebox[] }>('/me/gameboxes'),
  submit: (flag: string) =>
    api<SubmitResult>('/submissions', { method: 'POST', body: JSON.stringify({ flag }) }),
  submitBatch: (flags: string[]) =>
    api<{ results: BatchSubmissionResult[] }>('/submissions/batch', {
      method: 'POST',
      body: JSON.stringify({ flags }),
    }),
  selfReset: (gameboxId: number) =>
    api<ResetResult>(`/me/gameboxes/${gameboxId}/reset`, { method: 'POST' }),
  bulletins: (eventId: number) =>
    api<{ bulletins: BulletinRow[] }>(`/events/${eventId}/bulletins`),
  submissions: () => api<{ submissions: MySubmission[] }>('/me/submissions'),
  members: (teamId: number) => api<{ members: TeamMember[] }>(`/teams/${teamId}/members`),
  rename: (teamId: number, name: string, affiliation: string) =>
    api<Team>(`/teams/${teamId}`, {
      method: 'PATCH',
      body: JSON.stringify({ name, affiliation }),
    }),
  removeMember: (teamId: number, userId: number) =>
    api<void>(`/teams/${teamId}/members/${userId}`, { method: 'DELETE' }),
}
