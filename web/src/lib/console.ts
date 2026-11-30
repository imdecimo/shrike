import { api } from './api'
import type {
  AdjustmentView, AdminBulletin, AlertView, AuditEntry, GameboxView, Overview, RoundView,
} from './types'

export const consoleApi = {
  overview: (eventId: number) => api<{ overview: Overview }>(`/admin/events/${eventId}/overview`),
  gameboxes: (eventId: number) =>
    api<{ gameboxes: GameboxView[]; counts: Record<string, number> }>(`/admin/events/${eventId}/gameboxes`),
  reset: (gameboxId: number) =>
    api<{ gamebox_id: number; host_port: number; port_changed: boolean }>(`/admin/gameboxes/${gameboxId}/reset`, {
      method: 'POST',
    }),
  reconcile: (eventId: number) =>
    api<{ checked: number; running: number; stopped: number; missing: number; errors: number }>(
      `/admin/events/${eventId}/gameboxes/reconcile`,
      { method: 'POST' },
    ),
  provision: (eventId: number) =>
    api<{ job_id: number; status: string }>(`/admin/events/${eventId}/gameboxes/provision`, { method: 'POST' }),
  rounds: (eventId: number) => api<{ rounds: RoundView[] }>(`/admin/events/${eventId}/rounds`),
  recompute: (eventId: number, seq: number) =>
    api<{ rounds: number }>(`/admin/events/${eventId}/rounds/${seq}/recompute`, { method: 'POST' }),
  adjustments: (eventId: number, seq: number) =>
    api<{ adjustments: AdjustmentView[] }>(`/admin/events/${eventId}/rounds/${seq}/adjustments`),
  createAdjustment: (body: { event_id: number; team_id: number; round_id: number; points: number; reason: string }) =>
    api<{ adjustment: AdjustmentView; recompute_required: boolean }>('/admin/score-adjustments', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  alerts: (eventId: number, limit = 50) =>
    api<{ alerts: AlertView[] }>(`/admin/events/${eventId}/alerts?limit=${limit}`),
  bulletins: (eventId: number) => api<{ bulletins: AdminBulletin[] }>(`/admin/events/${eventId}/bulletins`),
  createBulletin: (
    eventId: number,
    body: { title: string; body: string; severity: AdminBulletin['severity']; published: boolean },
  ) =>
    api<{ bulletin: AdminBulletin }>(`/admin/events/${eventId}/bulletins`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  updateBulletin: (
    eventId: number,
    bulletinId: number,
    body: { title: string; body: string; severity: AdminBulletin['severity'] },
  ) =>
    api<{ bulletin: AdminBulletin }>(`/admin/events/${eventId}/bulletins/${bulletinId}`, {
      method: 'PATCH',
      body: JSON.stringify(body),
    }),
  publishBulletin: (eventId: number, bulletinId: number) =>
    api<{ bulletin: AdminBulletin }>(`/admin/events/${eventId}/bulletins/${bulletinId}/publish`, {
      method: 'POST',
    }),
  deleteBulletin: (eventId: number, bulletinId: number) =>
    api<void>(`/admin/events/${eventId}/bulletins/${bulletinId}`, { method: 'DELETE' }),
  audit: (eventId: number | undefined, params: { action?: string; beforeId?: number; limit?: number }) => {
    const query = new URLSearchParams({
      action: params.action ?? '',
      before_id: String(params.beforeId ?? 0),
      limit: String(params.limit ?? 50),
    })
    if (eventId !== undefined) query.set('event_id', String(eventId))
    return api<{ entries: AuditEntry[]; next_before_id: number | null }>(`/admin/audit?${query.toString()}`)
  },
}
