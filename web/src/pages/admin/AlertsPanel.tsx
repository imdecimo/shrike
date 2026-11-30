import { useQuery } from '@tanstack/react-query'
import { Badge } from '@/components/ui/badge'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { consoleApi } from '@/lib/console'

const ruleLabels: Record<string, string> = {
  shared_flag: '共享 Flag',
  volume_spike: '提交量异常',
  ip_cluster: 'IP 聚集',
}

const severityLabels: Record<string, string> = {
  info: '提示',
  warning: '警告',
  critical: '严重',
}

function formatTime(iso: string): string {
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return iso
  return date.toLocaleString('zh-CN', { dateStyle: 'medium', timeStyle: 'medium' })
}

export function AlertsPanel({ eventId }: { eventId: number }) {
  const query = useQuery({
    queryKey: ['console-alerts', eventId],
    queryFn: () => consoleApi.alerts(eventId, 50),
    refetchInterval: 10_000,
    retry: false,
  })
  const alerts = query.data?.alerts ?? []
  return (
    <Card>
      <CardHeader><CardTitle>反作弊告警</CardTitle></CardHeader>
      <CardContent className="space-y-2">
        {query.isError ? <p className="text-sm text-red-400">告警加载失败。</p> : null}
        {alerts.map((item) => (
          <div key={item.id} className="rounded-lg border border-white/10 p-2 text-sm">
            <div className="flex items-center justify-between gap-2">
              <span>{ruleLabels[item.rule] ?? item.rule} · {item.subject}</span>
              <Badge variant={item.severity === 'critical' ? 'warning' : 'muted'}>
                {severityLabels[item.severity] ?? item.severity}
              </Badge>
            </div>
            <p className="mt-1 text-xs text-slate-500">{formatTime(item.created_at)}</p>
            <p className="mt-1 truncate text-xs text-slate-500" title={JSON.stringify(item.detail)}>
              {JSON.stringify(item.detail)}
            </p>
          </div>
        ))}
        {alerts.length === 0 && !query.isLoading && !query.isError ? (
          <p className="text-sm text-slate-500">暂无告警。</p>
        ) : null}
      </CardContent>
    </Card>
  )
}
