import { api } from './api'

export const accountApi = {
  changePassword: (currentPassword: string, newPassword: string) =>
    api<{ status: string }>('/auth/password', {
      method: 'POST',
      body: JSON.stringify({ current_password: currentPassword, new_password: newPassword }),
    }),
}
