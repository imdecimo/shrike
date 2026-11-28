import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { ApiError } from '@/lib/api'
import { targetsApi } from '@/lib/targets'
import type { Target } from '@/lib/types'
import { TargetForm, type TargetFormPayload } from './TargetForm'

const fieldLabels: Record<string, string> = {
  name: '名称',
  description: '描述',
  image: '镜像',
  internal_port: '内部端口',
  env: '环境变量',
  flag_delivery: 'Flag 投放方式',
  flag_file_path: 'Flag 文件路径',
  checker_type: 'Checker 类型',
  checker_path: 'Checker 脚本路径',
  checker_config: 'Checker 配置',
  cpu_limit: 'CPU 限制',
  memory_mb: '内存',
  pids_limit: '进程数',
  attack_points: '攻击分',
  defense_points: '防守分',
  enabled: '启用',
  order_index: '排序',
}

function errorMessage(error: unknown): string {
  if (error instanceof ApiError) return error.message
  return '操作失败，请稍后重试。'
}

function SubmitError({ error }: { error: unknown }) {
  if (!error) return null
  if (!(error instanceof ApiError)) {
    return <p className="text-sm text-red-400">保存失败，请稍后重试。</p>
  }
  return (
    <div className="space-y-1 text-sm text-red-400">
      <p>{error.message}</p>
      {error.fields && error.fields.length > 0 ? (
        <ul className="list-disc pl-5 text-xs">
          {error.fields.map((field, index) => (
            <li key={`${field.field}-${index}`}>
              {fieldLabels[field.field] ?? field.field}：{field.message}
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  )
}

function CheckerCell({ target }: { target: Target }) {
  return (
    <div className="space-y-0.5">
      <div>{target.checker_type === 'script' ? '脚本' : '内置 HTTP'}</div>
      <div className="text-xs text-slate-500">
        {target.checker_type === 'script' ? target.checker_path : 'HTTP 探测'}
      </div>
    </div>
  )
}

function ResourcesCell({ target }: { target: Target }) {
  return (
    <span>
      {target.cpu_limit} CPU · {target.memory_mb} MB · {target.pids_limit} PIDs
    </span>
  )
}

function PointsCell({ target }: { target: Target }) {
  return (
    <div className="space-y-0.5">
      <div>攻击 {target.attack_points}</div>
      <div className="text-xs text-slate-500">
        {target.defense_points === null ? '防守继承赛事' : `防守 ${target.defense_points}`}
      </div>
    </div>
  )
}

type Editor =
  | { eventId: number; mode: 'create' }
  | { eventId: number; mode: 'edit'; target: Target }

type TargetsPanelProps = {
  eventId: number
  editable: boolean
  readOnlyNotice?: string
}

export function TargetsPanel({ eventId, editable, readOnlyNotice }: TargetsPanelProps) {
  const queryClient = useQueryClient()
  const [editor, setEditor] = useState<Editor | null>(null)
  const [deleteError, setDeleteError] = useState<{ eventId: number; message: string | null }>({
    eventId,
    message: null,
  })

  const targetsQuery = useQuery({
    queryKey: ['targets', eventId],
    queryFn: () => targetsApi.list(eventId),
    retry: false,
  })

  const targets = targetsQuery.data?.targets ?? []
  const editorStale =
    editor !== null &&
    editor.mode === 'edit' &&
    targetsQuery.isSuccess &&
    !targets.some((target) => target.id === editor.target.id)
  // 权限/赛事状态收紧或靶机已被删除时，编辑器在渲染阶段直接关闭，不留可提交的旧表单。
  const activeEditor =
    editor?.eventId === eventId && editable && !editorStale ? editor : null

  const invalidate = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ['targets', eventId] }),
      queryClient.invalidateQueries({ queryKey: ['event', eventId] }),
    ])
  }

  const createTarget = useMutation({
    mutationFn: (payload: TargetFormPayload) => targetsApi.create(eventId, payload),
    onSuccess: async () => {
      setEditor(null)
      await invalidate()
    },
  })

  const updateTarget = useMutation({
    mutationFn: ({ id, payload }: { id: number; payload: TargetFormPayload }) =>
      targetsApi.update(eventId, id, payload),
    onSuccess: async () => {
      setEditor(null)
      await invalidate()
    },
  })

  const deleteTarget = useMutation({
    mutationFn: (id: number) => targetsApi.remove(eventId, id),
    onSuccess: async () => {
      setDeleteError({ eventId, message: null })
      await invalidate()
    },
    onError: (error) => {
      setDeleteError({ eventId, message: errorMessage(error) })
    },
  })

  const openCreate = () => {
    createTarget.reset()
    updateTarget.reset()
    setEditor({ eventId, mode: 'create' })
  }

  const openEdit = (target: Target) => {
    createTarget.reset()
    updateTarget.reset()
    setEditor({ eventId, mode: 'edit', target })
  }

  const closeEditor = () => {
    createTarget.reset()
    updateTarget.reset()
    setEditor(null)
  }

  const handleDelete = (target: Target) => {
    const confirmed = window.confirm(`确定要删除靶机「${target.name}」吗？删除后无法恢复。`)
    if (!confirmed) return
    setDeleteError({ eventId, message: null })
    deleteTarget.mutate(target.id)
  }

  const errors = deleteError.eventId === eventId ? deleteError.message : null
  const submitError =
    activeEditor?.mode === 'edit' ? updateTarget.error : activeEditor ? createTarget.error : null
  const submitting = createTarget.isPending || updateTarget.isPending

  return (
    <Card>
      <CardHeader className="gap-3 sm:flex-row sm:items-start sm:justify-between">
        <div className="space-y-1">
          <CardTitle>靶机</CardTitle>
          <CardDescription>
            共 {targets.length} 台靶机。{editable ? '只有草稿状态的赛事可以修改靶机。' : ''}
          </CardDescription>
        </div>
        {editable && !activeEditor ? (
          <Button onClick={openCreate}>添加靶机</Button>
        ) : null}
      </CardHeader>
      <CardContent className="space-y-4">
        {!editable ? (
          <p className="rounded-lg border border-white/10 bg-white/5 px-3 py-2 text-sm text-slate-400">
            {readOnlyNotice ??
              '赛事当前状态不可编辑靶机，只有草稿状态的赛事可以修改靶机；返回草稿后可在此新增、编辑或删除。'}
          </p>
        ) : null}

        {errors ? <p className="text-sm text-red-400">{errors}</p> : null}

        {activeEditor ? (
          <div className="rounded-xl border border-white/10 bg-slate-900/60 p-4">
            <div className="mb-4 flex items-start justify-between gap-4">
              <div>
                <h3 className="text-base font-medium text-slate-100">
                  {activeEditor.mode === 'edit' ? '编辑靶机' : '新增靶机'}
                </h3>
                <p className="mt-1 text-xs text-slate-500">
                  脚本路径相对 CHECKER_DIR；环境变量与 Checker 配置填写 JSON 对象。
                </p>
              </div>
              <Button variant="ghost" size="sm" onClick={closeEditor}>
                取消
              </Button>
            </div>
            <SubmitError error={submitError} />
            <div className="mt-4">
              <TargetForm
                key={activeEditor.mode === 'edit' ? `edit-${activeEditor.target.id}` : 'create'}
                initial={activeEditor.mode === 'edit' ? activeEditor.target : undefined}
                submitting={submitting}
                onSubmit={async (payload) => {
                  if (activeEditor.mode === 'edit') {
                    await updateTarget.mutateAsync({ id: activeEditor.target.id, payload })
                  } else {
                    await createTarget.mutateAsync(payload)
                  }
                }}
              />
            </div>
          </div>
        ) : null}

        {targetsQuery.isLoading ? (
          <p className="text-sm text-slate-400">正在加载靶机…</p>
        ) : null}

        {targetsQuery.isError ? (
          <div className="space-y-3">
            <p className="text-sm text-red-400">{errorMessage(targetsQuery.error)}</p>
            <Button variant="outline" onClick={() => void targetsQuery.refetch()}>
              重试
            </Button>
          </div>
        ) : null}

        {!targetsQuery.isLoading && !targetsQuery.isError ? (
          <div className="rounded-xl border border-white/10 bg-slate-900/40">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>名称</TableHead>
                  <TableHead>镜像</TableHead>
                  <TableHead>端口</TableHead>
                  <TableHead>Checker</TableHead>
                  <TableHead>资源</TableHead>
                  <TableHead>分值</TableHead>
                  <TableHead>启用</TableHead>
                  {editable ? <TableHead className="text-right">操作</TableHead> : null}
                </TableRow>
              </TableHeader>
              <TableBody>
                {targets.length === 0 ? (
                  <TableRow>
                    <TableCell
                      colSpan={editable ? 8 : 7}
                      className="py-8 text-center text-sm text-slate-400"
                    >
                      还没有靶机。{editable ? '点击右上角“添加靶机”开始配置。' : ''}
                    </TableCell>
                  </TableRow>
                ) : (
                  targets.map((target) => (
                    <TableRow key={target.id}>
                      <TableCell className="font-medium text-slate-100">{target.name}</TableCell>
                      <TableCell className="text-slate-300">{target.image}</TableCell>
                      <TableCell>{target.internal_port}</TableCell>
                      <TableCell>
                        <CheckerCell target={target} />
                      </TableCell>
                      <TableCell>
                        <ResourcesCell target={target} />
                      </TableCell>
                      <TableCell>
                        <PointsCell target={target} />
                      </TableCell>
                      <TableCell>
                        <Badge variant={target.enabled ? 'success' : 'muted'}>
                          {target.enabled ? '启用' : '停用'}
                        </Badge>
                      </TableCell>
                      {editable ? (
                        <TableCell className="text-right">
                          <div className="flex justify-end gap-2">
                            <Button
                              variant="outline"
                              size="sm"
                              onClick={() => openEdit(target)}
                            >
                              编辑
                            </Button>
                            <Button
                              variant="destructive"
                              size="sm"
                              disabled={deleteTarget.isPending}
                              onClick={() => handleDelete(target)}
                            >
                              删除
                            </Button>
                          </div>
                        </TableCell>
                      ) : null}
                    </TableRow>
                  ))
                )}
              </TableBody>
            </Table>
          </div>
        ) : null}
      </CardContent>
    </Card>
  )
}
