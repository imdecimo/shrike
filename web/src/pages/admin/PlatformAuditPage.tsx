import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Select } from '@/components/ui/select'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { consoleApi } from '@/lib/console'
import { eventsApi } from '@/lib/events'
import type { AuditEntry } from '@/lib/types'

function detailText(entry: AuditEntry): string {
  if (entry.detail === null) return '—'
  const raw = JSON.stringify(entry.detail)
  return raw.length > 80 ? `${raw.slice(0, 77)}…` : raw
}

function detailTitle(entry: AuditEntry): string | undefined {
  return entry.detail === null ? undefined : JSON.stringify(entry.detail)
}

function formatTime(iso: string): string {
  if (!iso) return '—'
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return iso
  return date.toLocaleString('zh-CN', { dateStyle: 'medium', timeStyle: 'medium' })
}

export function PlatformAuditPage() {
  const [eventDraft, setEventDraft] = useState('')
  const [actionDraft, setActionDraft] = useState('')
  const [filters, setFilters] = useState({ eventId: undefined as number | undefined, action: '', beforeId: 0 })
  const [refresh, setRefresh] = useState(0)
  const [pages, setPages] = useState<AuditEntry[]>([])

  const eventsQuery = useQuery({ queryKey: ['admin-events'], queryFn: eventsApi.list, retry: false })

  const query = useQuery({
    queryKey: ['platform-audit', filters, refresh],
    queryFn: () => consoleApi.audit(filters.eventId, { action: filters.action, beforeId: filters.beforeId, limit: 50 }),
    retry: false,
  })

  const entries = [...pages, ...(query.data?.entries ?? [])]
  const next = query.data?.next_before_id ?? null

  return (
    <section className="space-y-6">
      <div>
        <h1 className="text-2xl font-semibold">平台审计</h1>
        <p className="mt-1 text-sm text-slate-400">查看所有赛事的管理操作记录，可按赛事与动作筛选。</p>
      </div>
      <Card>
        <CardHeader className="gap-3 sm:flex-row sm:items-end sm:justify-between">
          <CardTitle>审计日志</CardTitle>
          <div className="flex items-end gap-2">
            <div className="space-y-1">
              <Label htmlFor="platform-audit-event">赛事</Label>
              <Select
                id="platform-audit-event"
                value={eventDraft}
                onChange={(e) => setEventDraft(e.target.value)}
              >
                <option value="">全部赛事</option>
                {(eventsQuery.data?.events ?? []).map((event) => (
                  <option key={event.id} value={String(event.id)}>
                    {event.name}
                  </option>
                ))}
              </Select>
            </div>
            <div className="space-y-1">
              <Label htmlFor="platform-audit-action">动作过滤</Label>
              <Input
                id="platform-audit-action"
                value={actionDraft}
                onChange={(e) => setActionDraft(e.target.value)}
                placeholder="例如 score.adjusted"
              />
              <p className="text-xs text-slate-500">精确匹配动作名</p>
            </div>
            <Button
              onClick={() => {
                setPages([])
                setFilters({
                  eventId: eventDraft === '' ? undefined : Number(eventDraft),
                  action: actionDraft.trim(),
                  beforeId: 0,
                })
                // 查询条件没变时也要重新拉取，给 queryKey 一个自增 nonce。
                setRefresh((current) => current + 1)
              }}
            >
              查询
            </Button>
          </div>
        </CardHeader>
        <CardContent className="space-y-3">
          {query.isError ? (
            <div className="space-y-3">
              <p className="text-sm text-red-400">审计加载失败，请重试。</p>
              <Button
                variant="outline"
                size="sm"
                onClick={() => void query.refetch()}
                disabled={query.isFetching}
              >
                重试
              </Button>
            </div>
          ) : null}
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
                    <TableCell className="text-xs">{formatTime(entry.created_at)}</TableCell>
                    <TableCell>{entry.actor_username || '—'}</TableCell>
                    <TableCell className="font-mono text-xs">{entry.action}</TableCell>
                    <TableCell className="text-xs">
                      {entry.target_type}
                      {entry.target_id ? `#${entry.target_id}` : ''}
                    </TableCell>
                    <TableCell className="text-xs">{entry.ip}</TableCell>
                    <TableCell className="max-w-[20rem] truncate text-xs" title={detailTitle(entry)}>
                      {detailText(entry)}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
          {query.isLoading && entries.length === 0 ? (
            <p className="text-sm text-slate-500">正在加载…</p>
          ) : null}
          {entries.length === 0 && !query.isLoading && !query.isError ? (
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
    </section>
  )
}
