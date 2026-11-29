import { useEffect, useState } from 'react'
import type { BulletinRow } from '@/lib/types'

const tone: Record<BulletinRow['severity'], string> = {
  info: 'border-cyan-400/40 text-cyan-200',
  warning: 'border-amber-400/50 text-amber-200',
  critical: 'border-red-500/60 text-red-200',
}

export function BulletinTicker({ bulletins, intervalMs = 8000 }: { bulletins: BulletinRow[]; intervalMs?: number }) {
  const [index, setIndex] = useState(0)
  useEffect(() => {
    if (bulletins.length <= 1) return
    const id = window.setInterval(() => setIndex((value) => (value + 1) % bulletins.length), intervalMs)
    return () => window.clearInterval(id)
  }, [bulletins.length, intervalMs])
  useEffect(() => {
    if (index >= bulletins.length) setIndex(0)
  }, [bulletins.length, index])

  const current = bulletins[index]
  if (!current) {
    return <p className="rounded-2xl border border-white/10 bg-slate-900/80 p-5 text-slate-500">暂无公告</p>
  }
  return (
    <section
      className={`rounded-2xl border bg-slate-900/80 p-5 ${tone[current.severity]}`}
      aria-live="polite"
      aria-label="赛事公告"
      data-testid="bulletin-ticker"
    >
      <div className="flex items-center justify-between text-xs uppercase tracking-[0.3em]">
        <span>{current.severity === 'info' ? '公告' : current.severity === 'warning' ? '注意' : '紧急'}</span>
        <span>
          {index + 1}/{bulletins.length}
        </span>
      </div>
      <h3 className="mt-2 text-2xl font-semibold">{current.title}</h3>
      <p className="mt-1 line-clamp-2 text-lg text-slate-300">{current.body}</p>
    </section>
  )
}
