import { useQuery } from '@tanstack/react-query'
import { ApiError, api, setCSRFToken } from './api'

export type Me = {
  user: { id: number; username: string; role: string }
  csrf_token: string
}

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
          return null
        }
        throw err
      }
    },
    retry: false,
    staleTime: 30_000,
  })
}
