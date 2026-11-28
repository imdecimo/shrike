import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import type { FormEvent } from 'react'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Select } from '@/components/ui/select'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { ApiError } from '@/lib/api'
import { useMe } from '@/lib/auth'
import { staffApi } from '@/lib/staff'
import type { StaffMember } from '@/lib/types'

const roleLabels: Record<StaffMember['role'], string> = {
  admin: '管理员',
  referee: '裁判',
}

function errorMessage(error: unknown): string {
  if (error instanceof ApiError) return error.message
  return '操作失败，请稍后重试。'
}

type StaffPanelProps = {
  eventId: number
}

export function StaffPanel({ eventId }: StaffPanelProps) {
  const queryClient = useQueryClient()
  const meQuery = useMe()
  const [username, setUsername] = useState('')
  const [role, setRole] = useState<StaffMember['role']>('referee')
  const [deleteError, setDeleteError] = useState<{ eventId: number; message: string | null }>({
    eventId,
    message: null,
  })

  const meLoaded = meQuery.isSuccess && meQuery.data !== null
  const isPlatformAdmin = meQuery.data?.user.role === 'platform_admin'

  const staffQuery = useQuery({
    queryKey: ['staff', eventId],
    queryFn: () => staffApi.list(eventId),
    retry: false,
  })

  const invalidateStaff = () =>
    queryClient.invalidateQueries({ queryKey: ['staff', eventId] })

  const addStaff = useMutation({
    mutationFn: (payload: { username: string; role: StaffMember['role'] }) =>
      staffApi.add(eventId, payload.username, payload.role),
    onSuccess: async () => {
      setUsername('')
      setRole('referee')
      await invalidateStaff()
    },
  })

  const removeStaff = useMutation({
    mutationFn: (userId: number) => staffApi.remove(eventId, userId),
    onSuccess: async () => {
      setDeleteError({ eventId, message: null })
      await invalidateStaff()
    },
    onError: (error) => {
      setDeleteError({ eventId, message: errorMessage(error) })
    },
  })

  const handleSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    const trimmed = username.trim()
    if (!trimmed) return
    addStaff.mutate({ username: trimmed, role })
  }

  const handleRemove = (member: StaffMember) => {
    const confirmed = window.confirm(
      `确定要将「${member.username}」从该赛事的 Staff 中移除吗？`,
    )
    if (!confirmed) return
    setDeleteError({ eventId, message: null })
    removeStaff.mutate(member.user_id)
  }

  const staff = staffQuery.data?.staff ?? []
  const addError = addStaff.error ? errorMessage(addStaff.error) : null
  const removeError = deleteError.eventId === eventId ? deleteError.message : null

  return (
    <Card>
      <CardHeader>
        <div className="space-y-1">
          <CardTitle>Staff</CardTitle>
          <CardDescription>共 {staff.length} 名 Staff 成员。</CardDescription>
        </div>
      </CardHeader>
      <CardContent className="space-y-4">
        {isPlatformAdmin ? (
          <form
            onSubmit={handleSubmit}
            className="flex flex-wrap items-end gap-3 rounded-xl border border-white/10 bg-slate-900/60 p-4"
          >
            <div className="w-48 space-y-1">
              <Label htmlFor="staff-username">用户名</Label>
              <Input
                id="staff-username"
                value={username}
                placeholder="输入已注册的用户名"
                disabled={addStaff.isPending}
                onChange={(event) => setUsername(event.target.value)}
              />
            </div>
            <div className="w-32 space-y-1">
              <Label htmlFor="staff-role">角色</Label>
              <Select
                id="staff-role"
                value={role}
                disabled={addStaff.isPending}
                onChange={(event) => setRole(event.target.value as StaffMember['role'])}
              >
                <option value="admin">管理员</option>
                <option value="referee">裁判</option>
              </Select>
            </div>
            <Button type="submit" disabled={addStaff.isPending}>
              {addStaff.isPending ? '正在添加…' : '添加 Staff'}
            </Button>
          </form>
        ) : null}

        {meLoaded && !isPlatformAdmin ? (
          <p className="rounded-lg border border-white/10 bg-white/5 px-3 py-2 text-sm text-slate-400">
            只有平台管理员可以添加或移除 Staff，当前为只读视图。
          </p>
        ) : null}

        {addError ? <p className="text-sm text-red-400">{addError}</p> : null}
        {removeError ? <p className="text-sm text-red-400">{removeError}</p> : null}

        {staffQuery.isLoading ? (
          <p className="text-sm text-slate-400">正在加载 Staff…</p>
        ) : null}

        {staffQuery.isError ? (
          <div className="space-y-3">
            <p className="text-sm text-red-400">{errorMessage(staffQuery.error)}</p>
            <Button variant="outline" onClick={() => void staffQuery.refetch()}>
              重试
            </Button>
          </div>
        ) : null}

        {!staffQuery.isLoading && !staffQuery.isError ? (
          <div className="rounded-xl border border-white/10 bg-slate-900/40">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>用户名</TableHead>
                  <TableHead>角色</TableHead>
                  {isPlatformAdmin ? <TableHead className="text-right">操作</TableHead> : null}
                </TableRow>
              </TableHeader>
              <TableBody>
                {staff.length === 0 ? (
                  <TableRow>
                    <TableCell
                      colSpan={isPlatformAdmin ? 3 : 2}
                      className="py-8 text-center text-sm text-slate-400"
                    >
                      还没有 Staff 成员。
                    </TableCell>
                  </TableRow>
                ) : (
                  staff.map((member) => (
                    <TableRow key={member.user_id}>
                      <TableCell className="font-medium text-slate-100">
                        {member.username}
                      </TableCell>
                      <TableCell className="text-slate-300">
                        {roleLabels[member.role]}
                      </TableCell>
                      {isPlatformAdmin ? (
                        <TableCell className="text-right">
                          <Button
                            variant="destructive"
                            size="sm"
                            disabled={removeStaff.isPending}
                            onClick={() => handleRemove(member)}
                          >
                            删除
                          </Button>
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
