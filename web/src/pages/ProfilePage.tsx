import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState, type ChangeEvent } from 'react'
import { Avatar } from '@/components/Avatar'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { accountApi } from '@/lib/account'
import { ApiError } from '@/lib/api'
import { useMe } from '@/lib/auth'

function errorMessage(error: unknown): string {
  if (error instanceof ApiError) return error.message
  return '操作失败，请稍后重试。'
}

export function ProfilePage() {
  const me = useMe()
  const queryClient = useQueryClient()
  const [file, setFile] = useState<File | null>(null)
  const [inputKey, setInputKey] = useState(0)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')

  const upload = useMutation({
    mutationFn: (selected: File) => accountApi.uploadAvatar(selected),
    onSuccess: async () => {
      setFile(null)
      setInputKey((key) => key + 1)
      setError('')
      setNotice('头像已更新。')
      await queryClient.invalidateQueries({ queryKey: ['me'] })
    },
    onError: (err) => {
      setNotice('')
      setError(errorMessage(err))
    },
  })

  const remove = useMutation({
    mutationFn: () => accountApi.removeAvatar(),
    onSuccess: async () => {
      setError('')
      setNotice('头像已移除。')
      await queryClient.invalidateQueries({ queryKey: ['me'] })
    },
    onError: (err) => {
      setNotice('')
      setError(errorMessage(err))
    },
  })

  if (me.isLoading) {
    return <p className="p-8 text-slate-400">正在加载账号信息…</p>
  }

  if (!me.data) {
    return <p className="p-8 text-slate-400">请先登录后再管理账号。</p>
  }

  const { username, role, avatar_url: avatarUrl } = me.data.user
  const roleName = role === 'platform_admin' ? '平台管理员' : '普通用户'

  function selectFile(event: ChangeEvent<HTMLInputElement>) {
    setFile(event.target.files?.[0] ?? null)
    setError('')
    setNotice('')
  }

  return (
    <div className="mx-auto max-w-md">
      <Card>
        <CardHeader>
          <div className="space-y-1">
            <CardTitle>账号设置</CardTitle>
            <CardDescription>上传头像后会显示在顶部用户区、队伍成员与用户列表。</CardDescription>
          </div>
        </CardHeader>
        <CardContent className="space-y-5">
          <div className="flex items-center gap-4">
            <Avatar username={username} avatarUrl={avatarUrl} size="lg" />
            <div>
              <p className="font-medium text-slate-100">{username}</p>
              <p className="text-sm text-slate-400">{roleName}</p>
            </div>
          </div>
          <div className="space-y-2">
            <Label htmlFor="avatar-file">选择头像</Label>
            <Input
              key={inputKey}
              id="avatar-file"
              type="file"
              accept="image/png,image/jpeg"
              aria-label="选择头像"
              onChange={selectFile}
            />
            <p className="text-xs text-slate-500">支持 PNG / JPEG，边长 32–1024，最大 2MB。</p>
          </div>
          {error ? <p className="text-sm text-red-400">{error}</p> : null}
          {notice ? <p className="text-sm text-emerald-300">{notice}</p> : null}
          <div className="flex items-center gap-2">
            <Button
              type="button"
              onClick={() => {
                if (file) upload.mutate(file)
              }}
              disabled={!file || upload.isPending}
            >
              {upload.isPending ? '正在上传…' : '上传头像'}
            </Button>
            <Button
              type="button"
              variant="outline"
              onClick={() => remove.mutate()}
              disabled={!avatarUrl || remove.isPending}
            >
              {remove.isPending ? '正在移除…' : '移除头像'}
            </Button>
          </div>
        </CardContent>
      </Card>
    </div>
  )
}
