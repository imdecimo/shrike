import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { Avatar } from '@/components/Avatar'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Select } from '@/components/ui/select'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { ApiError } from '@/lib/api'
import type { AdminUser } from '@/lib/types'
import { usersApi } from '@/lib/users'

const roleLabels: Record<AdminUser['role'], string> = {
  user: '选手',
  platform_admin: '平台管理员',
}

function errorMessage(error: unknown): string {
  if (error instanceof ApiError) return error.message
  return '操作失败，请稍后重试。'
}

function formatTime(iso: string): string {
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return iso
  return date.toLocaleString('zh-CN', { dateStyle: 'medium', timeStyle: 'short' })
}

export function UsersPage() {
  const queryClient = useQueryClient()
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [role, setRole] = useState<AdminUser['role']>('user')
  const [actionError, setActionError] = useState('')
  const [notice, setNotice] = useState('')

  const usersQuery = useQuery({
    queryKey: ['admin-users'],
    queryFn: usersApi.list,
    retry: false,
  })

  const invalidate = () => queryClient.invalidateQueries({ queryKey: ['admin-users'] })

  const createUser = useMutation({
    mutationFn: (payload: { username: string; password: string; role: AdminUser['role'] }) =>
      usersApi.create(payload),
    onSuccess: async () => {
      setUsername('')
      setPassword('')
      setRole('user')
      setActionError('')
      setNotice('账号已创建')
      await invalidate()
    },
    onError: (error) => setActionError(errorMessage(error)),
  })

  const toggleDisabled = useMutation({
    mutationFn: (payload: { id: number; disabled: boolean }) =>
      usersApi.setDisabled(payload.id, payload.disabled),
    onSuccess: async (_data, payload) => {
      setActionError('')
      setNotice(payload.disabled ? '账号已禁用' : '账号已启用')
      await invalidate()
    },
    onError: (error) => setActionError(errorMessage(error)),
  })

  const resetPassword = useMutation({
    mutationFn: (payload: { id: number; password: string }) =>
      usersApi.resetPassword(payload.id, payload.password),
    onSuccess: () => {
      setActionError('')
      setNotice('密码已重置')
    },
    onError: (error) => setActionError(errorMessage(error)),
  })

  const handleCreate = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    const trimmed = username.trim()
    if (!trimmed) return
    createUser.mutate({ username: trimmed, password, role })
  }

  const handleToggle = (user: AdminUser) => {
    const verb = user.disabled ? '启用' : '禁用'
    if (!window.confirm(`确定要${verb}账号「${user.username}」吗？`)) return
    toggleDisabled.mutate({ id: user.id, disabled: !user.disabled })
  }

  const handleReset = (user: AdminUser) => {
    const next = window.prompt(`为「${user.username}」设置新密码（至少 10 个字符）`)
    if (next === null) return
    if (next.length < 10) {
      setActionError('密码至少 10 个字符')
      return
    }
    resetPassword.mutate({ id: user.id, password: next })
  }

  const users = usersQuery.data?.users ?? []

  return (
    <Card>
      <CardHeader>
        <div className="space-y-1">
          <CardTitle>用户</CardTitle>
          <CardDescription>共 {users.length} 个账号；禁用会立即阻止其重新登录。</CardDescription>
        </div>
      </CardHeader>
      <CardContent className="space-y-4">
        <form
          onSubmit={handleCreate}
          className="flex flex-wrap items-end gap-3 rounded-xl border border-white/10 bg-slate-900/60 p-4"
        >
          <div className="w-48 space-y-1">
            <Label htmlFor="new-username">用户名</Label>
            <Input
              id="new-username"
              value={username}
              disabled={createUser.isPending}
              onChange={(event) => setUsername(event.target.value)}
            />
          </div>
          <div className="w-56 space-y-1">
            <Label htmlFor="new-password">初始密码</Label>
            <Input
              id="new-password"
              type="password"
              value={password}
              disabled={createUser.isPending}
              onChange={(event) => setPassword(event.target.value)}
            />
          </div>
          <div className="w-36 space-y-1">
            <Label htmlFor="new-role">角色</Label>
            <Select
              id="new-role"
              value={role}
              disabled={createUser.isPending}
              onChange={(event) => setRole(event.target.value as AdminUser['role'])}
            >
              <option value="user">选手</option>
              <option value="platform_admin">平台管理员</option>
            </Select>
          </div>
          <Button type="submit" disabled={createUser.isPending || !username.trim() || password.length < 10}>
            {createUser.isPending ? '正在创建…' : '创建账号'}
          </Button>
        </form>

        {actionError ? <p className="text-sm text-red-400">{actionError}</p> : null}
        {notice ? <p className="text-sm text-emerald-300">{notice}</p> : null}

        {usersQuery.isLoading ? <p className="text-sm text-slate-400">正在加载用户…</p> : null}
        {usersQuery.isError ? (
          <div className="space-y-3">
            <p className="text-sm text-red-400">{errorMessage(usersQuery.error)}</p>
            <Button variant="outline" onClick={() => void usersQuery.refetch()}>
              重试
            </Button>
          </div>
        ) : null}

        {!usersQuery.isLoading && !usersQuery.isError ? (
          <div className="rounded-xl border border-white/10 bg-slate-900/40">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>ID</TableHead>
                  <TableHead>用户名</TableHead>
                  <TableHead>角色</TableHead>
                  <TableHead>状态</TableHead>
                  <TableHead>创建时间</TableHead>
                  <TableHead className="text-right">操作</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {users.length === 0 ? (
                  <TableRow>
                    <TableCell colSpan={6} className="text-center text-sm text-slate-400">
                      还没有账号。
                    </TableCell>
                  </TableRow>
                ) : (
                  users.map((user) => (
                    <TableRow key={user.id}>
                      <TableCell className="font-mono text-slate-400">{user.id}</TableCell>
                      <TableCell>
                        <div className="flex items-center gap-2">
                          <Avatar username={user.username} avatarUrl={user.avatar_url} size="sm" />
                          <span>{user.username}</span>
                        </div>
                      </TableCell>
                      <TableCell>{roleLabels[user.role] ?? user.role}</TableCell>
                      <TableCell>
                        <Badge variant={user.disabled ? 'danger' : 'success'}>
                          {user.disabled ? '已禁用' : '正常'}
                        </Badge>
                      </TableCell>
                      <TableCell className="text-slate-400">{formatTime(user.created_at)}</TableCell>
                      <TableCell className="text-right">
                        <div className="flex justify-end gap-2">
                          <Button
                            variant="outline"
                            size="xs"
                            disabled={toggleDisabled.isPending}
                            onClick={() => handleToggle(user)}
                          >
                            {user.disabled ? '启用' : '禁用'}
                          </Button>
                          <Button
                            variant="outline"
                            size="xs"
                            disabled={resetPassword.isPending}
                            onClick={() => handleReset(user)}
                          >
                            重置密码
                          </Button>
                        </div>
                      </TableCell>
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
