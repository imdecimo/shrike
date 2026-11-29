import { useQuery } from '@tanstack/react-query'
import { useEffect, useReducer, useState } from 'react'
import { api } from '@/lib/api'
import { connectRealtime, wsURL, type RealtimeStatus } from '@/lib/realtime'
import type { ScreenEvent } from '@/lib/types'
import { applyMessage, initialScreenState } from './state'

export function ScreenPage() {
  const token = new URLSearchParams(window.location.search).get('token') ?? ''
  const [status, setStatus] = useState<RealtimeStatus>('connecting')
  const [state, dispatch] = useReducer(applyMessage, initialScreenState)
  const screen = useQuery({
    queryKey: ['screen', token],
    queryFn: () => api<ScreenEvent>(`/screen/${encodeURIComponent(token)}`),
    enabled: token !== '',
    retry: false,
  })

  useEffect(() => {
    if (!screen.data) return
    const client = connectRealtime({
      url: wsURL(screen.data.event_id, screen.data.topics, { token }),
      onMessage: (msg) => dispatch(msg),
      onStatus: setStatus,
    })
    return () => client.close()
  }, [screen.data, token])

  if (!token) {
    return <p className="p-10 text-2xl text-red-300">缺少大屏凭证（?token=…）</p>
  }
  if (screen.isError) {
    return <p className="p-10 text-2xl text-red-300">大屏凭证无效</p>
  }
  if (!screen.data) {
    return <p className="p-10 text-2xl text-slate-300">正在连接大屏…</p>
  }
  return (
    <section className="min-h-screen bg-slate-950 p-8 text-slate-100" data-testid="screen">
      <header className="flex items-baseline justify-between">
        <h1 className="text-4xl font-semibold tracking-wide">{screen.data.name}</h1>
        <span className="text-sm uppercase tracking-widest text-slate-400">{status}</span>
      </header>
      <p className="mt-4 text-slate-400">
        回合 {state.round.round?.seq ?? '—'} · {state.scoreboard.scores.length} 支队伍 ·{' '}
        {state.submissions.length} 条最近提交
      </p>
    </section>
  )
}
