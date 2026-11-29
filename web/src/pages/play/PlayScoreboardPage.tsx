import { useEffect, useReducer } from 'react'
import { Link } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { Button, buttonVariants } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { ApiError } from '@/lib/api'
import { playerApi } from '@/lib/player'
import { connectRealtime, wsURL } from '@/lib/realtime'
import type { RealtimeTopic } from '@/lib/types'
import { RoundClock } from '@/pages/screen/RoundClock'
import { applyMessage, initialScreenState } from '@/pages/screen/state'
import { PlayPageShell } from './PageShell'
import { useRequireLogin } from './useRequireLogin'

const playerTopics: RealtimeTopic[] = ['scoreboard', 'round', 'bulletins']

function errorText(error: unknown): string {
  if (error instanceof ApiError) return error.message
  return '操作失败，请稍后重试。'
}

function isNoEvent(error: unknown): boolean {
  return error instanceof ApiError && error.status === 404
}

export function PlayScoreboardPage() {
  const me = useRequireLogin()
  const [state, dispatch] = useReducer(applyMessage, initialScreenState)
  const eventQuery = useQuery({ queryKey: ['player-event'], queryFn: playerApi.event, retry: false })
  const teamQuery = useQuery({ queryKey: ['player-team'], queryFn: playerApi.team, retry: false })
  const event = eventQuery.data
  const eventId = event?.id
  const team = teamQuery.data?.team ?? null

  useEffect(() => {
    // Team-less users have no subscription to open: the socket would just
    // stream a board they cannot join.
    if (eventId === undefined || !team) return
    const client = connectRealtime({
      url: wsURL(eventId, playerTopics),
      onMessage: (msg) => dispatch(msg),
    })
    return () => client.close()
  }, [eventId, team])

  if (me.isLoading || eventQuery.isLoading || teamQuery.isLoading) {
    return <PlayPageShell title="实时榜单"><p className="text-slate-400">加载中…</p></PlayPageShell>
  }
  if (eventQuery.isError && !isNoEvent(eventQuery.error)) {
    return (
      <PlayPageShell title="实时榜单">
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
  if (!event) {
    return <PlayPageShell title="实时榜单"><p className="text-slate-400">当前没有可参与的赛事。</p></PlayPageShell>
  }
  if (!team) {
    return (
      <PlayPageShell title="实时榜单" subtitle={event.name}>
        <Card>
          <CardContent className="space-y-3 pt-6">
            <p className="text-sm text-slate-300">加入队伍后才能订阅实时榜单。</p>
            <Link to="/play/team" className={buttonVariants()}>
              前往我的队伍
            </Link>
          </CardContent>
        </Card>
      </PlayPageShell>
    )
  }

  return (
    <PlayPageShell title="实时榜单" subtitle={event.name}>
      <RoundClock round={state.round.round} eventStatus={state.round.event_status} />
      <Card>
        <CardHeader><CardTitle>排名</CardTitle></CardHeader>
        <CardContent>
          <table className="w-full text-sm">
            <thead>
              <tr className="text-left text-xs text-slate-500">
                <th className="py-2">#</th>
                <th>队伍</th>
                <th className="text-right">攻击</th>
                <th className="text-right">总分</th>
              </tr>
            </thead>
            <tbody>
              {state.scoreboard.scores.map((row) => (
                <tr key={row.team_id} className="border-t border-white/10">
                  <td className="py-2 font-mono text-slate-500">{row.rank}</td>
                  <td>{row.team_name}</td>
                  <td className="text-right font-mono text-cyan-300">+{row.live_attack}</td>
                  <td className="text-right font-mono font-semibold">{row.live_total}</td>
                </tr>
              ))}
            </tbody>
          </table>
          {state.scoreboard.scores.length === 0 ? (
            <p className="py-6 text-center text-slate-500">等待第一回合开始</p>
          ) : null}
        </CardContent>
      </Card>
      {state.bulletins.length > 0 ? (
        <Card>
          <CardHeader><CardTitle>赛事公告</CardTitle></CardHeader>
          <CardContent className="space-y-2">
            {state.bulletins.slice(0, 3).map((item) => (
              <div key={item.id}>
                <p className="text-sm font-medium">{item.title}</p>
                <p className="text-xs text-slate-400">{item.body}</p>
              </div>
            ))}
          </CardContent>
        </Card>
      ) : null}
    </PlayPageShell>
  )
}
