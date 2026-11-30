import { api } from './api'
import type { AdminUser } from './types'

export const usersApi = {
  list: () => api<{ users: AdminUser[] }>('/admin/users'),
  create: (body: { username: string; password: string; role: AdminUser['role'] }) =>
    api<{ user: { id: number; username: string; role: string } }>('/admin/users', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  setDisabled: (id: number, disabled: boolean) =>
    api<{ user: { id: number; disabled: boolean } }>(`/admin/users/${id}`, {
      method: 'PATCH',
      body: JSON.stringify({ disabled }),
    }),
  resetPassword: (id: number, newPassword: string) =>
    api<{ user: { id: number } }>(`/admin/users/${id}/reset-password`, {
      method: 'POST',
      body: JSON.stringify({ new_password: newPassword }),
    }),
}
