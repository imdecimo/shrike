import { Badge } from '@/components/ui/badge'
import { cn } from '@/lib/utils'
import type { PreflightReport as PreflightReportData } from '@/lib/types'

type PreflightReportProps = {
  report?: PreflightReportData
  className?: string
}

export function PreflightReport({ report, className }: PreflightReportProps) {
  if (!report) return null

  const checks = report.checks ?? []
  const failedCount = checks.filter((check) => !check.ok).length

  return (
    <div
      className={cn(
        'space-y-3 rounded-lg border border-white/10 bg-slate-950/40 p-4',
        className,
      )}
      role="status"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-sm font-semibold text-slate-100">预检结果</h3>
        {checks.length > 0 ? (
          <Badge variant={report.ok ? 'success' : 'danger'}>
            {report.ok ? '全部通过' : '预检未通过'}
          </Badge>
        ) : null}
      </div>

      {checks.length === 0 ? (
        <p className="text-sm text-slate-400">暂无预检项。</p>
      ) : (
        <>
          <ul className="space-y-2">
            {checks.map((check, index) => {
              const warning = check.ok && check.warning
              return (
                <li
                  key={`${check.name}-${index}`}
                  className="flex flex-wrap items-start gap-2 text-sm"
                >
                  <Badge
                    variant={!check.ok ? 'danger' : warning ? 'warning' : 'success'}
                    className="mt-0.5"
                  >
                    {!check.ok ? '未通过' : warning ? '警告' : '通过'}
                  </Badge>
                  <span className="mt-0.5 shrink-0 font-mono text-xs text-slate-500">
                    {check.name}
                  </span>
                  <span
                    className={cn(
                      'min-w-0 flex-1',
                      !check.ok
                        ? 'text-red-400'
                        : warning
                          ? 'text-amber-300'
                          : 'text-emerald-300',
                    )}
                  >
                    {check.message}
                  </span>
                </li>
              )
            })}
          </ul>
          {!report.ok && failedCount > 0 ? (
            <p className="text-xs text-slate-400">{failedCount} 项检查未通过</p>
          ) : null}
        </>
      )}
    </div>
  )
}
