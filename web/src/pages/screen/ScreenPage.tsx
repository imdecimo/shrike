import { useQuery } from '@tanstack/react-query'
import { useEffect, useReducer, useState } from 'react'
import { api } from '@/lib/api'
import { connectRealtime, wsURL, type RealtimeStatus } from '@/lib/realtime'
import type { ScreenEvent } from '@/lib/types'
import { AttackFeed } from './AttackFeed'
import { BulletinTicker } from './BulletinTicker'
import { RoundClock } from './RoundClock'
import { ScoreBoard } from './ScoreBoard'
import { ScoreRaceChart } from './ScoreRaceChart'
import { SlaMatrix } from './SlaMatrix'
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
    <section className="min-h-screen bg-slate-950 p-6 text-slate-100" data-testid="screen">
      <header className="mb-6 flex items-baseline justify-between">
        <h1 className="text-4xl font-semibold tracking-wide">{screen.data.name}</h1>
        <span className="text-sm uppercase tracking-widest text-slate-400">{status}</span>
      </header>
      <div className="grid gap-4 xl:grid-cols-3">
        <div className="space-y-4 xl:col-span-2">
          <RoundClock round={state.round.round} eventStatus={state.round.event_status} />
          <ScoreRaceChart history={state.history} scores={state.scoreboard.scores} />
        </div>
        <ScoreBoard scores={state.scoreboard.scores} />
        <div className="xl:col-span-2">
          <SlaMatrix gameboxes={Object.values(state.gameboxes)} checks={state.checks} />
        </div>
        <AttackFeed submissions={state.submissions} />
        <div className="xl:col-span-3">
          <BulletinTicker bulletins={state.bulletins} />
        </div>
      </div>
    </section>
  )
}
