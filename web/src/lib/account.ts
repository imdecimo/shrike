import { api } from './api'

export const accountApi = {
  changePassword: (currentPassword: string, newPassword: string) =>
    api<{ status: string }>('/auth/password', {
      method: 'POST',
      body: JSON.stringify({ current_password: currentPassword, new_password: newPassword }),
    }),
  uploadAvatar: (file: File) => {
    const form = new FormData()
    form.set('file', file)
    return api<{ avatar_url: string }>('/account/avatar', { method: 'POST', body: form })
  },
  removeAvatar: () => api<void>('/account/avatar', { method: 'DELETE' }),
}
