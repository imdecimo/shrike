import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { consoleApi } from '@/lib/console'
import type { AuditEntry } from '@/lib/types'

function detailText(entry: AuditEntry): string {
  const raw = JSON.stringify(entry.detail ?? {})
  return raw.length > 80 ? `${raw.slice(0, 77)}…` : raw
}

export function AuditPanel({ eventId }: { eventId: number }) {
  const [actionDraft, setActionDraft] = useState('')
  const [filters, setFilters] = useState({ action: '', beforeId: 0 })
  const [pages, setPages] = useState<AuditEntry[]>([])

  const query = useQuery({
    queryKey: ['audit', eventId, filters],
    queryFn: () => consoleApi.audit(eventId, { action: filters.action, beforeId: filters.beforeId, limit: 50 }),
    retry: false,
  })

  const entries = [...pages, ...(query.data?.entries ?? [])]
  const next = query.data?.next_before_id ?? null

  return (
    <Card>
      <CardHeader className="gap-3 sm:flex-row sm:items-end sm:justify-between">
        <CardTitle>审计日志</CardTitle>
        <div className="flex items-end gap-2">
          <div className="space-y-1">
            <Label htmlFor="audit-action">动作过滤</Label>
            <Input
              id="audit-action"
              value={actionDraft}
              onChange={(e) => setActionDraft(e.target.value)}
              placeholder="例如 score."
            />
          </div>
          <Button
            onClick={() => {
              setPages([])
              setFilters({ action: actionDraft.trim(), beforeId: 0 })
            }}
          >
            查询
          </Button>
        </div>
      </CardHeader>
      <CardContent className="space-y-3">
        {query.isError ? <p className="text-sm text-red-400">审计加载失败，请重试。</p> : null}
        <div className="overflow-x-auto">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>时间</TableHead>
                <TableHead>操作者</TableHead>
                <TableHead>动作</TableHead>
                <TableHead>对象</TableHead>
                <TableHead>IP</TableHead>
                <TableHead>详情</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {entries.map((entry) => (
                <TableRow key={entry.id}>
                  <TableCell>{entry.created_at}</TableCell>
                  <TableCell>{entry.actor_username || '—'}</TableCell>
                  <TableCell className="font-mono text-xs">{entry.action}</TableCell>
                  <TableCell className="text-xs">
                    {entry.target_type}{entry.target_id ? `#${entry.target_id}` : ''}
                  </TableCell>
                  <TableCell className="text-xs">{entry.ip}</TableCell>
                  <TableCell className="max-w-[20rem] truncate text-xs" title={JSON.stringify(entry.detail)}>
                    {detailText(entry)}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
        {entries.length === 0 && !query.isLoading ? (
          <p className="text-sm text-slate-500">没有匹配的审计记录。</p>
        ) : null}
        {next !== null ? (
          <Button
            variant="outline"
            size="sm"
            onClick={() => {
              setPages(entries)
              setFilters((current) => ({ ...current, beforeId: next }))
            }}
          >
            加载更多
          </Button>
        ) : null}
      </CardContent>
    </Card>
  )
}
