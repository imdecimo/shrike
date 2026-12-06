import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Avatar } from '@/components/Avatar'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { ApiError } from '@/lib/api'
import { playerApi } from '@/lib/player'
import { PlayPageShell } from './PageShell'
import { useRequireLogin } from './useRequireLogin'

const statusLabel: Record<string, string> = {
  pending: '待审核',
  approved: '已通过',
  rejected: '已拒绝',
}

function errorText(error: unknown): string {
  if (error instanceof ApiError) return error.message
  return '操作失败，请稍后重试。'
}

function isNoEvent(error: unknown): boolean {
  return error instanceof ApiError && error.status === 404
}

export function PlayTeamPage() {
  const me = useRequireLogin()
  const queryClient = useQueryClient()
  const [mode, setMode] = useState<'create' | 'join'>('create')
  const [name, setName] = useState('')
  const [affiliation, setAffiliation] = useState('')
  const [inviteCode, setInviteCode] = useState('')
  const [renameDraft, setRenameDraft] = useState<{
    teamId: number
    name: string
    affiliation: string
  } | null>(null)

  const eventQuery = useQuery({ queryKey: ['player-event'], queryFn: playerApi.event, retry: false })
  const teamQuery = useQuery({ queryKey: ['player-team'], queryFn: playerApi.team, retry: false })
  const team = teamQuery.data?.team ?? null
  const membersQuery = useQuery({
    queryKey: ['player-team-members', team?.id],
    queryFn: () => playerApi.members(team!.id),
    enabled: team !== null,
  })

  const refresh = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ['player-team'] }),
      queryClient.invalidateQueries({ queryKey: ['player-team-members'] }),
    ])
  }

  const createTeam = useMutation({
    mutationFn: () => playerApi.createTeam(eventQuery.data!.id, name.trim(), affiliation.trim()),
    onSuccess: refresh,
  })
  const joinTeam = useMutation({
    mutationFn: () => playerApi.joinTeam(inviteCode.trim()),
    onSuccess: refresh,
  })
  const renameTeam = useMutation({
    mutationFn: (draft: { name: string; affiliation: string }) =>
      playerApi.rename(team!.id, draft.name, draft.affiliation),
    onSuccess: refresh,
  })
  const removeMember = useMutation({
    mutationFn: (userId: number) => playerApi.removeMember(team!.id, userId),
    onSuccess: refresh,
  })

  if (me.isLoading || eventQuery.isLoading || teamQuery.isLoading) {
    return <PlayPageShell title="我的队伍"><p className="text-slate-400">加载中…</p></PlayPageShell>
  }
  if (eventQuery.isError && !isNoEvent(eventQuery.error)) {
    return (
      <PlayPageShell title="我的队伍">
        <Card>
          <CardContent className="space-y-3 pt-6">
            <p className="text-sm text-red-400">{errorText(eventQuery.error)}</p>
            <Button
              variant="outline"
              disabled={eventQuery.isFetching}
              onClick={() => void eventQuery.refetch()}
            >
              重试
            </Button>
          </CardContent>
        </Card>
      </PlayPageShell>
    )
  }
  if (!eventQuery.data) {
    return <PlayPageShell title="我的队伍"><p className="text-slate-400">当前没有可参与的赛事。</p></PlayPageShell>
  }
  if (teamQuery.isError) {
    return (
      <PlayPageShell title="我的队伍">
        <Card>
          <CardContent className="space-y-3 pt-6">
            <p className="text-sm text-red-400">{errorText(teamQuery.error)}</p>
            <Button
              variant="outline"
              disabled={teamQuery.isFetching}
              onClick={() => void teamQuery.refetch()}
            >
              重试
            </Button>
          </CardContent>
        </Card>
      </PlayPageShell>
    )
  }

  const event = eventQuery.data
  const registrationOpen = event.status === 'registration' && event.registration_mode !== 'closed'
  const registrationClosedReason =
    event.status !== 'registration'
      ? `赛事已进入 ${event.status}，当前不能创建或加入队伍。`
      : '赛事当前未开放报名，无法创建或加入队伍。'
  const myMember = membersQuery.data?.members.find((m) => m.user_id === me.data?.user.id)
  const isCaptain = myMember?.role === 'captain'

  if (!team) {
    const mutation = mode === 'create' ? createTeam : joinTeam
    return (
      <PlayPageShell title="我的队伍" subtitle={registrationOpen ? `${event.name} · 报名阶段` : event.name}>
        {!registrationOpen ? (
          <p className="text-sm text-amber-300">{registrationClosedReason}</p>
        ) : (
          <>
            <div className="flex gap-2">
              <Button variant={mode === 'create' ? 'default' : 'outline'} onClick={() => setMode('create')}>
                新建队伍
              </Button>
              <Button variant={mode === 'join' ? 'default' : 'outline'} onClick={() => setMode('join')}>
                加入队伍
              </Button>
            </div>
            <Card>
              <CardContent className="space-y-3 pt-6">
                {mode === 'create' ? (
                  <>
                    <div className="space-y-1">
                      <Label htmlFor="team-name">队名</Label>
                      <Input id="team-name" value={name} onChange={(e) => setName(e.target.value)} />
                    </div>
                    <div className="space-y-1">
                      <Label htmlFor="team-affiliation">单位/学校</Label>
                      <Input id="team-affiliation" value={affiliation} onChange={(e) => setAffiliation(e.target.value)} />
                    </div>
                    <Button
                      disabled={!name.trim() || mutation.isPending}
                      onClick={() => mutation.mutate()}
                    >
                      创建队伍
                    </Button>
                  </>
                ) : (
                  <>
                    <div className="space-y-1">
                      <Label htmlFor="invite-code">邀请码</Label>
                      <Input id="invite-code" value={inviteCode} onChange={(e) => setInviteCode(e.target.value)} />
                    </div>
                    <Button
                      disabled={!inviteCode.trim() || mutation.isPending}
                      onClick={() => mutation.mutate()}
                    >
                      确认加入
                    </Button>
                  </>
                )}
                {mutation.error ? <p className="text-sm text-red-400">{errorText(mutation.error)}</p> : null}
              </CardContent>
            </Card>
          </>
        )}
      </PlayPageShell>
    )
  }

  const rename =
    renameDraft?.teamId === team.id
      ? renameDraft
      : { teamId: team.id, name: team.name, affiliation: team.affiliation ?? '' }

  return (
    <PlayPageShell
      title={team.name}
      subtitle={team.affiliation || '未填写单位'}
      actions={<Badge variant={team.status === 'approved' ? 'success' : 'warning'}>{statusLabel[team.status] ?? team.status}</Badge>}
    >
      <Card>
        <CardHeader><CardTitle>邀请码</CardTitle></CardHeader>
        <CardContent className="flex items-center gap-3">
          <code className="rounded bg-white/10 px-3 py-1 text-sm">{team.invite_code}</code>
          <Button
            variant="outline"
            size="sm"
            onClick={() => void navigator.clipboard?.writeText(team.invite_code)}
          >
            复制
          </Button>
        </CardContent>
      </Card>

      <Card>
        <CardHeader><CardTitle>成员</CardTitle></CardHeader>
        <CardContent className="space-y-2">
          {(membersQuery.data?.members ?? []).map((member) => (
            <div key={member.user_id} className="flex items-center justify-between gap-3">
              <div className="flex items-center gap-2">
                <Avatar username={member.username} avatarUrl={member.avatar_url} size="sm" />
                <span className="text-sm">
                  {member.username}
                  {member.user_id === me.data?.user.id ? '（我）' : ''}
                  <span className="ml-2 text-xs text-slate-500">{member.role === 'captain' ? '队长' : '队员'}</span>
                </span>
              </div>
              {isCaptain && registrationOpen && member.user_id !== me.data?.user.id ? (
                <Button
                  variant="ghost"
                  size="sm"
                  aria-label={`移除 ${member.username}`}
                  onClick={() => removeMember.mutate(member.user_id)}
                >
                  移除
                </Button>
              ) : null}
            </div>
          ))}
          {removeMember.error ? <p className="text-sm text-red-400">{errorText(removeMember.error)}</p> : null}
        </CardContent>
      </Card>

      {isCaptain && registrationOpen ? (
        <Card>
          <CardHeader><CardTitle>修改资料</CardTitle></CardHeader>
          <CardContent className="space-y-3">
            <div className="space-y-1">
              <Label htmlFor="rename-team">队名</Label>
              <Input
                id="rename-team"
                value={rename.name}
                onChange={(e) => setRenameDraft({ ...rename, name: e.target.value })}
              />
            </div>
            <div className="space-y-1">
              <Label htmlFor="rename-affiliation">单位/学校</Label>
              <Input
                id="rename-affiliation"
                value={rename.affiliation}
                onChange={(e) => setRenameDraft({ ...rename, affiliation: e.target.value })}
              />
            </div>
            <Button
              disabled={renameTeam.isPending || !rename.name.trim()}
              onClick={() => renameTeam.mutate({ name: rename.name, affiliation: rename.affiliation })}
            >
              保存
            </Button>
            {renameTeam.error ? <p className="text-sm text-red-400">{errorText(renameTeam.error)}</p> : null}
          </CardContent>
        </Card>
      ) : null}
    </PlayPageShell>
  )
}
