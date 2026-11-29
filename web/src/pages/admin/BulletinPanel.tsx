import { useState } from 'react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Select } from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import type { AdminBulletin } from '@/lib/types'

export function BulletinPanel({
  bulletins,
  canWrite,
  pending,
  onCreate,
  onUpdate,
  onPublish,
  onDelete,
}: {
  bulletins: AdminBulletin[]
  canWrite: boolean
  pending: boolean
  onCreate: (input: { title: string; body: string; severity: AdminBulletin['severity']; published: boolean }) => Promise<void>
  onUpdate: (id: number, input: { title: string; body: string; severity: AdminBulletin['severity'] }) => Promise<void>
  onPublish: (id: number) => void
  onDelete: (id: number) => void
}) {
  const [editing, setEditing] = useState<AdminBulletin | null>(null)
  const [title, setTitle] = useState('')
  const [body, setBody] = useState('')
  const [severity, setSeverity] = useState<AdminBulletin['severity']>('info')
  const [publishNow, setPublishNow] = useState(false)

  const reset = () => {
    setEditing(null)
    setTitle('')
    setBody('')
    setSeverity('info')
    setPublishNow(false)
  }

  const startEdit = (item: AdminBulletin) => {
    setEditing(item)
    setTitle(item.title)
    setBody(item.body)
    setSeverity(item.severity)
  }

  const submit = async () => {
    if (!title.trim() || !body.trim()) return
    try {
      if (editing) {
        await onUpdate(editing.id, { title: title.trim(), body: body.trim(), severity })
      } else {
        await onCreate({ title: title.trim(), body: body.trim(), severity, published: publishNow })
      }
    } catch {
      return
    }
    reset()
  }

  return (
    <Card>
      <CardHeader><CardTitle>公告</CardTitle></CardHeader>
      <CardContent className="space-y-4">
        {canWrite ? (
          <div className="space-y-2 rounded-lg border border-white/10 p-3">
            <div className="space-y-1">
              <Label htmlFor="bulletin-title">标题</Label>
              <Input id="bulletin-title" value={title} onChange={(e) => setTitle(e.target.value)} />
            </div>
            <div className="space-y-1">
              <Label htmlFor="bulletin-body">内容</Label>
              <Textarea id="bulletin-body" value={body} onChange={(e) => setBody(e.target.value)} />
            </div>
            <div className="flex flex-wrap items-center gap-3">
              <div className="space-y-1">
                <Label htmlFor="bulletin-severity">级别</Label>
                <Select
                  id="bulletin-severity"
                  value={severity}
                  onChange={(e) => setSeverity(e.target.value as AdminBulletin['severity'])}
                >
                  <option value="info">info</option>
                  <option value="warning">warning</option>
                  <option value="critical">critical</option>
                </Select>
              </div>
              {!editing ? (
                <label className="flex items-center gap-2 text-sm text-slate-300">
                  <input type="checkbox" checked={publishNow} onChange={(e) => setPublishNow(e.target.checked)} />
                  创建后立即发布
                </label>
              ) : null}
            </div>
            <div className="flex gap-2">
              <Button size="sm" disabled={pending || !title.trim() || !body.trim()} onClick={submit}>
                {editing ? '保存公告' : '新建公告'}
              </Button>
              {editing ? <Button size="sm" variant="ghost" onClick={reset}>取消</Button> : null}
            </div>
          </div>
        ) : null}

        <div className="space-y-2">
          {bulletins.map((item) => (
            <div key={item.id} className="rounded-lg border border-white/10 p-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <span className="font-medium">{item.title}</span>
                  <Badge variant={item.published_at ? 'success' : 'muted'} className="ml-2">
                    {item.published_at ? '已发布' : '草稿'}
                  </Badge>
                </div>
                {canWrite ? (
                  <div className="flex gap-1">
                    {!item.published_at ? (
                      <Button size="xs" variant="outline" disabled={pending} onClick={() => onPublish(item.id)}>
                        发布
                      </Button>
                    ) : null}
                    <Button size="xs" variant="ghost" onClick={() => startEdit(item)}>编辑</Button>
                    <Button size="xs" variant="destructive" disabled={pending} onClick={() => onDelete(item.id)}>
                      删除
                    </Button>
                  </div>
                ) : null}
              </div>
              <p className="mt-1 text-sm text-slate-400">{item.body}</p>
            </div>
          ))}
          {bulletins.length === 0 ? <p className="text-sm text-slate-500">还没有公告。</p> : null}
        </div>
      </CardContent>
    </Card>
  )
}
