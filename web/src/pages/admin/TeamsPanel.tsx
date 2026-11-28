import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import type { ChangeEvent } from 'react'
import { Badge, type BadgeVariant } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { ApiError } from '@/lib/api'
import { downloadText } from '@/lib/download'
import { teamsApi } from '@/lib/teams'
import type { EventStatus, FieldError, Team } from '@/lib/types'

const teamStatusMeta: Record<Team['status'], { label: string; variant: BadgeVariant }> = {
  pending: { label: '待审核', variant: 'warning' },
  approved: { label: '已通过', variant: 'success' },
  rejected: { label: '已拒绝', variant: 'danger' },
}

const importFieldLabels: Record<string, string> = {
  header: '表头',
  rows: '行数',
  row: '行',
  team_name: '队名',
  affiliation: '单位',
  captain_username: '队长用户名',
  member_usernames: '成员用户名',
}

type ImportState =
  | { eventId: number; kind: 'idle' }
  | { eventId: number; kind: 'success'; message: string; downloadFailed?: boolean }
  | { eventId: number; kind: 'error'; message: string; fields?: FieldError[] }

const downloadFailedMessage = '队伍已导入，但凭据文件下载失败，请点击重新下载。'

function errorMessage(error: unknown): string {
  if (error instanceof ApiError) return error.message
  return '操作失败，请稍后重试。'
}

function fieldLine(field: FieldError): string {
  const label = importFieldLabels[field.field] ?? field.field
  const row = field.row ?? 0
  return row > 0
    ? `第 ${row} 行 ${label}：${field.message}`
    : `${label}：${field.message}`
}

type TeamsPanelProps = {
  eventId: number
  status: EventStatus
  canManage?: boolean
  readOnlyNotice?: string
}

export function TeamsPanel({
  eventId,
  status,
  canManage = true,
  readOnlyNotice,
}: TeamsPanelProps) {
  const queryClient = useQueryClient()
  const [importState, setImportState] = useState<ImportState>({ eventId, kind: 'idle' })
  const [pendingCredentials, setPendingCredentials] = useState<{
    eventId: number
    text: string
  } | null>(null)
  const [statusError, setStatusError] = useState<{ eventId: number; message: string }>({
    eventId,
    message: '',
  })
  const canImport = canManage && (status === 'draft' || status === 'registration')
  const canApprove = canManage && status === 'registration'
  const notice = importState.eventId === eventId ? importState : { eventId, kind: 'idle' as const }
  const storedCredentials = pendingCredentials?.eventId === eventId ? pendingCredentials : null
  const approveError = statusError.eventId === eventId ? statusError.message : ''

  const teamsQuery = useQuery({
    queryKey: ['teams', eventId],
    queryFn: () => teamsApi.list(eventId),
    retry: false,
  })

  const updateStatus = useMutation({
    mutationFn: ({ teamId, next }: { teamId: number; next: 'approved' | 'rejected' }) =>
      teamsApi.updateStatus(eventId, teamId, next),
    onSuccess: async () => {
      setStatusError({ eventId, message: '' })
      await queryClient.invalidateQueries({ queryKey: ['teams', eventId] })
    },
    onError: (error) => {
      setStatusError({ eventId, message: errorMessage(error) })
    },
  })

  const importCsv = useMutation({
    mutationFn: (csv: string) => teamsApi.importCsv(eventId, csv),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['teams', eventId] })
    },
  })

  const handleFileChange = async (event: ChangeEvent<HTMLInputElement>) => {
    const input = event.currentTarget
    const file = input.files?.[0]
    if (!file) return
    setImportState({ eventId, kind: 'idle' })
    setPendingCredentials(null)
    let credentials: string
    try {
      const csv = await file.text()
      credentials = await importCsv.mutateAsync(csv)
    } catch (error) {
      setImportState({
        eventId,
        kind: 'error',
        message: errorMessage(error),
        fields: error instanceof ApiError ? error.fields : undefined,
      })
      input.value = ''
      return
    }
    input.value = ''
    setPendingCredentials({ eventId, text: credentials })
    // 导入与下载分开处理：下载失败不代表导入失败，保留凭据供用户重试。
    try {
      downloadText('credentials.csv', credentials)
      setImportState({
        eventId,
        kind: 'success',
        message: '队伍已导入，凭据文件已下载（credentials.csv）。',
      })
    } catch {
      setImportState({
        eventId,
        kind: 'success',
        message: downloadFailedMessage,
        downloadFailed: true,
      })
    }
  }

  const handleRedownload = () => {
    if (!storedCredentials) return
    try {
      downloadText('credentials.csv', storedCredentials.text)
      setPendingCredentials(null)
      setImportState({
        eventId,
        kind: 'success',
        message: '凭据文件已重新下载（credentials.csv）。',
      })
    } catch {
      setImportState({ eventId, kind: 'success', message: downloadFailedMessage, downloadFailed: true })
    }
  }

  const teams = teamsQuery.data?.teams ?? []
  const pendingCount = teams.filter((team) => team.status === 'pending').length

  return (
    <Card>
      <CardHeader>
        <div className="space-y-1">
          <CardTitle>队伍</CardTitle>
          <CardDescription>
            共 {teams.length} 支队伍
            {pendingCount > 0 ? `，其中 ${pendingCount} 支待审核。` : '。'}
          </CardDescription>
        </div>
      </CardHeader>
      <CardContent className="space-y-4">
        {canImport ? (
          <div className="space-y-3 rounded-xl border border-white/10 bg-slate-900/60 p-4">
            <div className="space-y-1">
              <h3 className="text-sm font-medium text-slate-100">CSV 批量导入</h3>
              <p className="text-xs text-slate-400">
                表头必须为{' '}
                <code className="font-mono text-slate-300">
                  team_name,affiliation,captain_username,member_usernames
                </code>
                ；member_usernames 用分号分隔，可以为空。单次最多导入 200 个账号。
              </p>
            </div>
            <div className="flex flex-wrap items-center gap-3">
              <input
                type="file"
                accept=".csv,text/csv"
                aria-label="导入队伍 CSV"
                disabled={importCsv.isPending}
                onChange={(event) => void handleFileChange(event)}
                className="block w-full max-w-sm cursor-pointer rounded-lg border border-white/10 bg-slate-950/60 px-3 py-2 text-sm text-slate-300 file:mr-3 file:rounded-md file:border-0 file:bg-white/10 file:px-3 file:py-1 file:text-sm file:text-slate-100"
              />
              {importCsv.isPending ? (
                <span className="text-sm text-slate-400">正在导入…</span>
              ) : null}
            </div>
            {notice.kind === 'success' ? (
              <div className="space-y-2">
                <p
                  className={
                    notice.downloadFailed ? 'text-sm text-amber-200' : 'text-sm text-emerald-300'
                  }
                >
                  {notice.message}
                </p>
                {notice.downloadFailed && storedCredentials ? (
                  <Button variant="outline" size="sm" onClick={handleRedownload}>
                    重新下载凭据
                  </Button>
                ) : null}
              </div>
            ) : null}
            {notice.kind === 'error' ? (
              <div className="space-y-1 text-sm text-red-400">
                <p>{notice.message}</p>
                {notice.fields && notice.fields.length > 0 ? (
                  <ul className="list-disc pl-5 text-xs">
                    {notice.fields.map((field, index) => (
                      <li key={`${field.field}-${field.row}-${index}`}>{fieldLine(field)}</li>
                    ))}
                  </ul>
                ) : null}
              </div>
            ) : null}
          </div>
        ) : null}

        {!canManage ? (
          <p className="rounded-lg border border-white/10 bg-white/5 px-3 py-2 text-sm text-slate-400">
            {readOnlyNotice ?? '当前为只读视图，裁判可以查看队伍名单，但无法导入或审批队伍。'}
          </p>
        ) : null}

        {canManage && !canImport && !canApprove ? (
          <p className="rounded-lg border border-white/10 bg-white/5 px-3 py-2 text-sm text-slate-400">
            赛事当前状态不可导入或审批队伍，只有草稿或报名中的赛事可以批量导入，报名中的赛事可以审批队伍。
          </p>
        ) : null}

        {canImport && !canApprove ? (
          <p className="rounded-lg border border-white/10 bg-white/5 px-3 py-2 text-sm text-slate-400">
            只有报名中的赛事可以审批队伍；进入报名阶段后可在下方通过或拒绝待审核队伍。
          </p>
        ) : null}

        {approveError ? <p className="text-sm text-red-400">{approveError}</p> : null}

        {teamsQuery.isLoading ? (
          <p className="text-sm text-slate-400">正在加载队伍…</p>
        ) : null}

        {teamsQuery.isError ? (
          <div className="space-y-3">
            <p className="text-sm text-red-400">{errorMessage(teamsQuery.error)}</p>
            <Button variant="outline" onClick={() => void teamsQuery.refetch()}>
              重试
            </Button>
          </div>
        ) : null}

        {!teamsQuery.isLoading && !teamsQuery.isError ? (
          <div className="rounded-xl border border-white/10 bg-slate-900/40">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>队名</TableHead>
                  <TableHead>单位</TableHead>
                  <TableHead>成员数</TableHead>
                  <TableHead>状态</TableHead>
                  <TableHead>邀请码</TableHead>
                  {canApprove ? <TableHead className="text-right">操作</TableHead> : null}
                </TableRow>
              </TableHeader>
              <TableBody>
                {teams.length === 0 ? (
                  <TableRow>
                    <TableCell
                      colSpan={canApprove ? 6 : 5}
                      className="py-8 text-center text-sm text-slate-400"
                    >
                      还没有队伍。
                      {canManage
                        ? canImport
                          ? '可通过上方 CSV 批量导入。'
                          : '报名开放后队伍会出现在这里。'
                        : '队伍名单为只读。'}
                    </TableCell>
                  </TableRow>
                ) : (
                  teams.map((team) => {
                    const meta = teamStatusMeta[team.status]
                    return (
                      <TableRow key={team.id}>
                        <TableCell className="font-medium text-slate-100">{team.name}</TableCell>
                        <TableCell className="text-slate-300">
                          {team.affiliation || '—'}
                        </TableCell>
                        <TableCell>{team.member_count}</TableCell>
                        <TableCell>
                          <Badge variant={meta.variant}>{meta.label}</Badge>
                        </TableCell>
                        <TableCell>
                          <code className="font-mono text-xs text-slate-300">
                            {team.invite_code}
                          </code>
                        </TableCell>
                        {canApprove ? (
                          <TableCell className="text-right">
                            {team.status === 'pending' ? (
                              <div className="flex justify-end gap-2">
                                <Button
                                  variant="outline"
                                  size="sm"
                                  disabled={updateStatus.isPending}
                                  onClick={() =>
                                    updateStatus.mutate({ teamId: team.id, next: 'approved' })
                                  }
                                >
                                  通过
                                </Button>
                                <Button
                                  variant="destructive"
                                  size="sm"
                                  disabled={updateStatus.isPending}
                                  onClick={() =>
                                    updateStatus.mutate({ teamId: team.id, next: 'rejected' })
                                  }
                                >
                                  拒绝
                                </Button>
                              </div>
                            ) : (
                              <span className="text-xs text-slate-500">—</span>
                            )}
                          </TableCell>
                        ) : null}
                      </TableRow>
                    )
                  })
                )}
              </TableBody>
            </Table>
          </div>
        ) : null}
      </CardContent>
    </Card>
  )
}
