import { useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { useState, type FormEvent } from 'react'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { api, ApiError } from '@/lib/api'
import { useMe } from '@/lib/auth'

export function LoginPage() {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  // 已有会话时 /api/auth/login 也要求 CSRF，这里先加载 me 以取到令牌；未登录会得到 401。
  const me = useMe()

  async function onSubmit(event: FormEvent) {
    event.preventDefault()
    setError('')
    try {
      const res = await api<{ user: { role: string } }>('/auth/login', {
        method: 'POST',
        body: JSON.stringify({ username, password }),
      })
      await queryClient.invalidateQueries({ queryKey: ['me'] })
      await navigate({ to: res.user.role === 'platform_admin' ? '/admin' : '/play' })
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '登录失败')
    }
  }

  return (
    <div className="flex min-h-[70vh] items-center justify-center">
      <Card className="w-full max-w-sm">
        <CardHeader>
          <CardTitle>登录</CardTitle>
        </CardHeader>
        <CardContent>
          <form className="space-y-4" onSubmit={onSubmit}>
            <div className="space-y-2">
              <Label htmlFor="username">用户名</Label>
              <Input id="username" value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" />
            </div>
            <div className="space-y-2">
              <Label htmlFor="password">密码</Label>
              <Input id="password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" />
            </div>
            {error && <p className="text-sm text-red-400">{error}</p>}
            <Button type="submit" className="w-full" disabled={me.isLoading}>
              登录
            </Button>
          </form>
          <p className="mt-4 text-center text-sm text-slate-400">
            <Link to="/register" className="text-cyan-300 hover:underline">
              还没有账号？注册
            </Link>
          </p>
          <p className="mt-2 text-center text-sm text-slate-400">
            <Link to="/setup" className="text-cyan-300 hover:underline">
              首次部署？前往初始化
            </Link>
          </p>
        </CardContent>
      </Card>
    </div>
  )
}
