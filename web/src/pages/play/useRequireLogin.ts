import { useNavigate } from '@tanstack/react-router'
import { useEffect } from 'react'
import { useMe } from '@/lib/auth'

export function useRequireLogin() {
  const me = useMe()
  const navigate = useNavigate()
  useEffect(() => {
    if (me.isSuccess && !me.data) {
      void navigate({ to: '/login' })
    }
  }, [me.isSuccess, me.data, navigate])
  return me
}
