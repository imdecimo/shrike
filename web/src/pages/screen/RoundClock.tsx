import { useEffect, useState } from 'react'
import type { EventStatus, RoundInfo } from '@/lib/types'

export function roundRemainingMs(round: RoundInfo | null, nowMs: number): number {
  if (!round || round.status === 'settled' || round.status === 'aborted') return 0
  if (round.status === 'settling') return 0
  const end = round.ended_at ? Date.parse(round.ended_at) : 0
  const effectNow = round.paused_at ? Date.parse(round.paused_at) : nowMs
  return Math.max(0, end - effectNow)
}

export function formatClock(ms: number): string {
  const total = Math.ceil(ms / 1000)
  const minutes = Math.floor(total / 60)
  const seconds = total % 60
  return `${String(minutes).padStart(2, '0')}:${String(seconds).padStart(2, '0')}`
}

export function RoundClock({
  round,
  eventStatus,
  now,
}: {
  round: RoundInfo | null
  eventStatus: EventStatus
  now?: number
}) {
  const [current, setCurrent] = useState(() => now ?? Date.now())
  useEffect(() => {
    setCurrent(now ?? Date.now())
  }, [now, round?.id, round?.paused_at, round?.ended_at])
  useEffect(() => {
    if (now !== undefined) return
    if (round?.paused_at || (eventStatus !== 'running' && eventStatus !== 'paused')) return
    const id = window.setInterval(() => setCurrent(Date.now()), 1000)
    return () => window.clearInterval(id)
  }, [now, round?.paused_at, eventStatus])

  const remaining = roundRemainingMs(round, current)
  const paused = Boolean(round?.paused_at)
  return (
    <div className="rounded-2xl border border-white/10 bg-slate-900/80 p-6 text-center" data-testid="round-clock">
      <p className="text-sm uppercase tracking-[0.3em] text-slate-400">
        {paused ? '回合暂停' : '本回合剩余'}
      </p>
      <p
        className={`mt-2 font-mono text-6xl font-bold tabular-nums ${remaining < 30_000 ? 'text-red-400' : 'text-cyan-300'}`}
        aria-live="polite"
      >
        {formatClock(remaining)}
      </p>
      <p className="mt-2 text-sm text-slate-500">
        第 {round?.seq ?? '—'} 回合 · {round?.status ?? eventStatus}
      </p>
    </div>
  )
}
