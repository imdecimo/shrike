import { useQuery } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { useEffect, useState, type FormEvent } from 'react'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { api, ApiError } from '@/lib/api'

type SetupStatus = { needs_setup: boolean }

export function SetupPage() {
  const [token, setToken] = useState('')
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const navigate = useNavigate()
  const status = useQuery({
    queryKey: ['setup-status'],
    queryFn: () => api<SetupStatus>('/setup/status'),
  })

  useEffect(() => {
    if (status.data && !status.data.needs_setup) {
      void navigate({ to: '/login' })
    }
  }, [status.data, navigate])

  if (status.data && !status.data.needs_setup) {
    return null
  }

  async function onSubmit(event: FormEvent) {
    event.preventDefault()
    setError('')
    try {
      await api('/setup', {
        method: 'POST',
        body: JSON.stringify({ token, username, password }),
      })
      await navigate({ to: '/login' })
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '初始化失败')
    }
  }

  return (
    <div className="flex min-h-[70vh] items-center justify-center">
      <Card className="w-full max-w-md">
        <CardHeader>
          <CardTitle>初始化平台</CardTitle>
        </CardHeader>
        <CardContent>
          <form className="space-y-4" onSubmit={onSubmit}>
            <div className="space-y-2">
              <Label htmlFor="token">初始化令牌</Label>
              <Input id="token" value={token} onChange={(e) => setToken(e.target.value)} />
            </div>
            <div className="space-y-2">
              <Label htmlFor="username">管理员用户名</Label>
              <Input id="username" value={username} onChange={(e) => setUsername(e.target.value)} />
            </div>
            <div className="space-y-2">
              <Label htmlFor="password">管理员密码</Label>
              <Input id="password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} />
            </div>
            {error && <p className="text-sm text-red-400">{error}</p>}
            <Button type="submit" className="w-full">创建管理员</Button>
          </form>
        </CardContent>
      </Card>
    </div>
  )
}
