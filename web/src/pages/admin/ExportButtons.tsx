import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { downloadText } from '@/lib/download'
import { exportApi } from '@/lib/export'

type Kind = 'scores' | 'submissions' | 'audit'

const labels: Record<Kind, string> = {
  scores: '导出成绩',
  submissions: '导出提交',
  audit: '导出审计',
}

export function ExportButtons({ eventId }: { eventId: number }) {
  const [pending, setPending] = useState<Kind | null>(null)
  const [error, setError] = useState('')

  const run = async (kind: Kind) => {
    setPending(kind)
    setError('')
    try {
      const text = await exportApi[kind](eventId)
      downloadText(`${kind}-${eventId}.csv`, text)
    } catch (err) {
      setError(err instanceof Error ? err.message : '导出失败，请稍后重试。')
    } finally {
      setPending(null)
    }
  }

  return (
    <div className="flex flex-wrap items-center gap-2">
      {(Object.keys(labels) as Kind[]).map((kind) => (
        <Button
          key={kind}
          variant="outline"
          size="sm"
          disabled={pending !== null}
          onClick={() => void run(kind)}
        >
          {pending === kind ? '导出中…' : labels[kind]}
        </Button>
      ))}
      {error ? (
        <span role="alert" className="text-sm text-red-400">
          {error}
        </span>
      ) : null}
    </div>
  )
}
