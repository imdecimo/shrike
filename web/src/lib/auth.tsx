import { useQuery } from '@tanstack/react-query'
import { ApiError, api, setCSRFToken } from './api'

export type Me = {
  user: { id: number; username: string; role: string; avatar_url?: string | null }
  csrf_token: string
}

export type SetupStatus = { needs_setup: boolean }

export function useMe() {
  return useQuery({
    queryKey: ['me'],
    queryFn: async (): Promise<Me | null> => {
      try {
        const me = await api<Me>('/auth/me')
        setCSRFToken(me.csrf_token)
        return me
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          setCSRFToken('')
          return null
        }
        throw err
      }
    },
    retry: false,
    staleTime: 30_000,
  })
}

export function useSetupStatus() {
  return useQuery({
    queryKey: ['setup-status'],
    queryFn: () => api<SetupStatus>('/setup/status'),
    retry: false,
  })
}
