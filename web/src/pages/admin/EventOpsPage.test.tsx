import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { consoleApi } from '@/lib/console'
import { eventsApi } from '@/lib/events'
import { teamsApi } from '@/lib/teams'
import type { AdminBulletin, Event, EventStatus, GameboxView, RealtimeMessage, RoundView, Team } from '@/lib/types'
import { EventOpsPage } from './EventOpsPage'

const realtime = vi.hoisted(() => ({
  handler: null as ((msg: RealtimeMessage) => void) | null,
  connects: 0,
  wsArg: null as { id: number; topics: string[] } | null,
}))
const auth = vi.hoisted(() => ({
  role: 'admin' as 'platform_admin' | 'admin' | 'referee' | 'none',
  status: 'running' as EventStatus,
}))

vi.mock('@/components/admin/EventContext', () => ({
  useEventContext: () => ({
    event: { id: 7, name: '运维赛事', status: auth.status },
    role: auth.role,
    roleLoading: false,
    canWrite: auth.role === 'platform_admin' || auth.role === 'admin',
    canManageEvent: auth.role === 'platform_admin' || auth.role === 'admin',
    canManageStaff: auth.role === 'platform_admin',
  }),
}))
vi.mock('@/lib/console', () => ({
  consoleApi: {
    overview: vi.fn(),
    gameboxes: vi.fn(),
    reset: vi.fn(),
    reconcile: vi.fn(),
    provision: vi.fn(),
    rounds: vi.fn(),
    recompute: vi.fn(),
    adjustments: vi.fn(),
    createAdjustment: vi.fn(),
    alerts: vi.fn(),
    bulletins: vi.fn(),
    createBulletin: vi.fn(),
    updateBulletin: vi.fn(),
    publishBulletin: vi.fn(),
    deleteBulletin: vi.fn(),
  },
}))
vi.mock('@/lib/events', () => ({ eventsApi: { transition: vi.fn() } }))
vi.mock('@/lib/teams', () => ({ teamsApi: { list: vi.fn() } }))
vi.mock('@/lib/realtime', () => ({
  wsURL: (id: number, topics: string[]) => {
    realtime.wsArg = { id, topics }
    return '/api/ws?event_id=7&topics=all'
  },
  connectRealtime: ({ onMessage }: { onMessage: (msg: RealtimeMessage) => void }) => {
    realtime.connects += 1
    realtime.handler = onMessage
    return { close: () => {} }
  },
}))

const blueBox: GameboxView = {
  id: 9, event_id: 7, team_id: 1, team_name: 'Blue', target_id: 10, target_name: 'shop',
  internal_port: 80, status: 'running', created_at: '', updated_at: '',
}

const settledRound: RoundView = {
  id: 1, event_id: 7, seq: 1, status: 'settled',
  planned_start_at: '', started_at: '', ended_at: '', paused_at: null,
}
const runningRound: RoundView = {
  id: 2, event_id: 7, seq: 3, status: 'running',
  planned_start_at: '', started_at: '', ended_at: '', paused_at: null,
}
const blueTeam: Team = {
  id: 1, event_id: 7, name: 'Blue', affiliation: '', invite_code: 'a',
  status: 'approved', member_count: 2, created_at: '', updated_at: '',
}
const draftBulletin: AdminBulletin = {
  id: 1, event_id: 7, title: '维护通知', body: '十分钟后开始', severity: 'warning',
  published_at: null, created_at: '', updated_at: '',
}

function overviewWith(eventStatus: EventStatus) {
  return {
    overview: {
      event_id: 7, event_status: eventStatus,
      round: { id: 2, seq: 3, status: 'running', started_at: null, ended_at: null, paused_at: null },
      gameboxes: { pending: 0, creating: 0, running: 5, stopped: 1, error: 0, removed: 0, total: 6 },
      checks: { ok: 4, mumble: 1, down: 1, error: 0, total: 6 },
      submissions: { total: 42, last_minute: 3 },
    },
  }
}

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <EventOpsPage />
    </QueryClientProvider>,
  )
}

describe('EventOpsPage', () => {
  beforeEach(() => {
    cleanup()
    auth.role = 'admin'
    auth.status = 'running'
    realtime.handler = null
    realtime.connects = 0
    realtime.wsArg = null
    vi.clearAllMocks()
    vi.mocked(consoleApi.overview).mockResolvedValue(overviewWith('running'))
    vi.mocked(consoleApi.gameboxes).mockResolvedValue({ gameboxes: [], counts: {} })
    vi.mocked(consoleApi.rounds).mockResolvedValue({ rounds: [] })
    vi.mocked(consoleApi.adjustments).mockResolvedValue({ adjustments: [] })
    vi.mocked(consoleApi.alerts).mockResolvedValue({ alerts: [] })
    vi.mocked(consoleApi.bulletins).mockResolvedValue({ bulletins: [] })
    vi.mocked(teamsApi.list).mockResolvedValue({ teams: [] })
  })

  it('renders overview counts and the live round', async () => {
    renderPage()
    expect(await screen.findByText('5 / 6')).toBeInTheDocument()
    expect(screen.getByText(/· 进行中/)).toBeInTheDocument()
    expect(screen.getByText('管理员')).toBeInTheDocument()
    expect(screen.getByText('42')).toBeInTheDocument()
    expect(screen.getByText('3')).toBeInTheDocument()
    await waitFor(() => expect(realtime.handler).not.toBeNull())
    act(() => {
      realtime.handler!({
        type: 'snapshot', topic: 'round', seq: 1, at: '',
        data: {
          event_status: 'running',
          round: { id: 2, seq: 3, status: 'running', started_at: null, ended_at: null, paused_at: null },
        },
      })
    })
    await waitFor(() => expect(screen.getByText(/第 3 回合/)).toBeInTheDocument())
  })

  it('renders the anti-cheat alerts panel', async () => {
    vi.mocked(consoleApi.alerts).mockResolvedValue({
      alerts: [
        {
          id: 1, event_id: 7, rule: 'shared_flag', severity: 'warning',
          subject: 'flag:1:2', detail: { teams: 3 }, created_at: '',
        },
      ],
    })
    renderPage()
    expect(await screen.findByText('反作弊告警')).toBeInTheDocument()
    expect(await screen.findByText('共享 Flag · flag:1:2')).toBeInTheDocument()
  })

  it('lets referees operate the console with a role badge', async () => {
    auth.role = 'referee'
    renderPage()
    expect(await screen.findByText(/· 裁判/)).toBeInTheDocument()
    expect(screen.getByText('裁判')).toBeInTheDocument()
    expect(screen.queryByText(/只读/)).toBeNull()
    expect(await screen.findByRole('button', { name: '暂停' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '结束' })).not.toBeInTheDocument()
  })

  it('leaves overview polling and the socket closed for non-staff', async () => {
    auth.role = 'none'
    renderPage()
    expect(await screen.findByText('无权访问')).toBeInTheDocument()
    expect(consoleApi.overview).not.toHaveBeenCalled()
    expect(realtime.connects).toBe(0)
  })

  it('subscribes the console socket to every staff topic', async () => {
    renderPage()
    await waitFor(() => expect(realtime.wsArg).not.toBeNull())
    expect(realtime.wsArg!.id).toBe(7)
    expect(realtime.wsArg!.topics).toEqual(
      expect.arrayContaining(['scoreboard', 'gameboxes', 'submissions', 'bulletins', 'round']),
    )
  })

  it('resets a gamebox and refetches the matrix', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true)
    vi.mocked(consoleApi.gameboxes).mockResolvedValue({ gameboxes: [blueBox], counts: {} })
    vi.mocked(consoleApi.reset).mockResolvedValue({ gamebox_id: 9, host_port: 20001, port_changed: false })
    renderPage()
    const resetButton = await screen.findByRole('button', { name: '重置 Blue shop' })
    expect(screen.getByRole('button', { name: '对账' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '拉起缺失实例' })).toBeInTheDocument()
    fireEvent.click(resetButton)
    expect(confirm).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(consoleApi.reset).toHaveBeenCalledWith(9))
    await waitFor(() => expect(vi.mocked(consoleApi.gameboxes).mock.calls.length).toBeGreaterThan(1))
  })

  it('skips the reset when the confirmation is cancelled', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
    vi.mocked(consoleApi.gameboxes).mockResolvedValue({ gameboxes: [blueBox], counts: {} })
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: '重置 Blue shop' }))
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(consoleApi.reset).not.toHaveBeenCalled()
  })

  it('lets referees reset instances but not reconcile or provision', async () => {
    auth.role = 'referee'
    vi.mocked(consoleApi.gameboxes).mockResolvedValue({ gameboxes: [blueBox], counts: {} })
    renderPage()
    expect(await screen.findByRole('button', { name: '重置 Blue shop' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '对账' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '拉起缺失实例' })).not.toBeInTheDocument()
  })

  it('pauses the event from the round panel and refetches rounds', async () => {
    vi.mocked(consoleApi.rounds).mockResolvedValue({ rounds: [runningRound] })
    vi.mocked(eventsApi.transition).mockResolvedValue({} as Event)
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: '暂停' }))
    await waitFor(() => expect(eventsApi.transition).toHaveBeenCalledWith(7, 'pause'))
    await waitFor(() => expect(vi.mocked(consoleApi.rounds).mock.calls.length).toBeGreaterThan(1))
  })

  it('finishes the event only after the confirmation', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
    vi.mocked(eventsApi.transition).mockResolvedValue({} as Event)
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: '结束' }))
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(eventsApi.transition).not.toHaveBeenCalled()
  })

  it('recomputes settled rounds from the earliest settled round', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true)
    vi.mocked(consoleApi.overview).mockResolvedValue(overviewWith('finished'))
    vi.mocked(consoleApi.rounds).mockResolvedValue({ rounds: [settledRound, runningRound] })
    vi.mocked(consoleApi.recompute).mockResolvedValue({ rounds: 1 })
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: /重算/ }))
    expect(confirm).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(consoleApi.recompute).toHaveBeenCalledWith(7, 1))
  })

  it('records an adjustment on the focused round', async () => {
    vi.mocked(consoleApi.rounds).mockResolvedValue({ rounds: [settledRound, runningRound] })
    vi.mocked(teamsApi.list).mockResolvedValue({ teams: [blueTeam] })
    vi.mocked(consoleApi.createAdjustment).mockResolvedValue({
      adjustment: {
        id: 5, event_id: 7, team_id: 1, round_id: 2, points: -20, reason: '迟到', created_by: 1, created_at: '',
      },
      recompute_required: false,
    })
    renderPage()
    await screen.findByRole('option', { name: 'Blue' })
    fireEvent.change(screen.getByLabelText('队伍'), { target: { value: '1' } })
    fireEvent.change(screen.getByLabelText('分值'), { target: { value: '-20' } })
    fireEvent.change(screen.getByLabelText('原因'), { target: { value: '迟到' } })
    fireEvent.click(screen.getByRole('button', { name: '记录加减分' }))
    await waitFor(() =>
      expect(consoleApi.createAdjustment).toHaveBeenCalledWith({
        event_id: 7, team_id: 1, round_id: 2, points: -20, reason: '迟到',
      }),
    )
  })

  it('nudges a recompute after adjusting a settled round', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true)
    vi.mocked(consoleApi.overview).mockResolvedValue(overviewWith('finished'))
    vi.mocked(consoleApi.rounds).mockResolvedValue({ rounds: [settledRound] })
    vi.mocked(teamsApi.list).mockResolvedValue({ teams: [blueTeam] })
    vi.mocked(consoleApi.createAdjustment).mockResolvedValue({
      adjustment: {
        id: 6, event_id: 7, team_id: 1, round_id: 1, points: -20, reason: '迟到', created_by: 1, created_at: '',
      },
      recompute_required: true,
    })
    vi.mocked(consoleApi.recompute).mockResolvedValue({ rounds: 1 })
    renderPage()
    await screen.findByRole('option', { name: 'Blue' })
    fireEvent.change(screen.getByLabelText('队伍'), { target: { value: '1' } })
    fireEvent.change(screen.getByLabelText('分值'), { target: { value: '-20' } })
    fireEvent.change(screen.getByLabelText('原因'), { target: { value: '迟到' } })
    fireEvent.click(screen.getByRole('button', { name: '记录加减分' }))
    expect(await screen.findByText('该回合已结算，需要重算后分数才会更新。')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '立即重算' }))
    expect(confirm).toHaveBeenCalledWith('从第 1 回合起重算全部已结算回合？')
    await waitFor(() => expect(consoleApi.recompute).toHaveBeenCalledWith(7, 1))
  })

  it('hides the recompute button while the event is running', async () => {
    vi.mocked(consoleApi.rounds).mockResolvedValue({ rounds: [settledRound, runningRound] })
    vi.mocked(teamsApi.list).mockResolvedValue({ teams: [blueTeam] })
    vi.mocked(consoleApi.createAdjustment).mockResolvedValue({
      adjustment: {
        id: 8, event_id: 7, team_id: 1, round_id: 2, points: -20, reason: '迟到', created_by: 1, created_at: '',
      },
      recompute_required: true,
    })
    renderPage()
    await screen.findByRole('option', { name: 'Blue' })
    fireEvent.change(screen.getByLabelText('队伍'), { target: { value: '1' } })
    fireEvent.change(screen.getByLabelText('分值'), { target: { value: '-20' } })
    fireEvent.change(screen.getByLabelText('原因'), { target: { value: '迟到' } })
    fireEvent.click(screen.getByRole('button', { name: '记录加减分' }))
    expect(await screen.findByText('该回合已结算，需要重算后分数才会更新。')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '立即重算' })).not.toBeInTheDocument()
    expect(screen.getByText('当前回合进行中，暂停后可重算。')).toBeInTheDocument()
  })

  it('clears the recompute notice when a new adjustment starts', async () => {
    vi.mocked(consoleApi.overview).mockResolvedValue(overviewWith('finished'))
    vi.mocked(consoleApi.rounds).mockResolvedValue({ rounds: [settledRound] })
    vi.mocked(teamsApi.list).mockResolvedValue({ teams: [blueTeam] })
    let resolveSecond: ((value: Awaited<ReturnType<typeof consoleApi.createAdjustment>>) => void) | undefined
    vi.mocked(consoleApi.createAdjustment)
      .mockResolvedValueOnce({
        adjustment: {
          id: 6, event_id: 7, team_id: 1, round_id: 1, points: -20, reason: '迟到', created_by: 1, created_at: '',
        },
        recompute_required: true,
      })
      .mockImplementationOnce(() =>
        new Promise<Awaited<ReturnType<typeof consoleApi.createAdjustment>>>((resolve) => {
          resolveSecond = resolve
        }),
      )
    renderPage()
    await screen.findByRole('option', { name: 'Blue' })

    const submit = (reason: string) => {
      fireEvent.change(screen.getByLabelText('队伍'), { target: { value: '1' } })
      fireEvent.change(screen.getByLabelText('分值'), { target: { value: '-20' } })
      fireEvent.change(screen.getByLabelText('原因'), { target: { value: reason } })
      fireEvent.click(screen.getByRole('button', { name: '记录加减分' }))
    }

    submit('迟到')
    await screen.findByText('该回合已结算，需要重算后分数才会更新。')
    submit('再次迟到')
    await waitFor(() =>
      expect(screen.queryByText('该回合已结算，需要重算后分数才会更新。')).not.toBeInTheDocument(),
    )
    await act(async () => {
      resolveSecond?.({
        adjustment: {
          id: 7, event_id: 7, team_id: 1, round_id: 1, points: -5, reason: '再次迟到', created_by: 1, created_at: '',
        },
        recompute_required: true,
      })
    })
    expect(await screen.findByText('该回合已结算，需要重算后分数才会更新。')).toBeInTheDocument()
  })

  it('manages bulletins from the console as an admin', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true)
    vi.mocked(consoleApi.bulletins).mockResolvedValue({ bulletins: [draftBulletin] })
    vi.mocked(consoleApi.createBulletin).mockResolvedValue({ bulletin: draftBulletin })
    vi.mocked(consoleApi.publishBulletin).mockResolvedValue({
      bulletin: { ...draftBulletin, published_at: '2026-11-29T00:00:00Z' },
    })
    vi.mocked(consoleApi.deleteBulletin).mockResolvedValue(undefined)
    renderPage()
    expect(await screen.findByText('维护通知')).toBeInTheDocument()
    expect(screen.getByText('草稿')).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText('标题'), { target: { value: '开赛' } })
    fireEvent.change(screen.getByLabelText('内容'), { target: { value: '五分钟后开始' } })
    fireEvent.click(screen.getByRole('button', { name: '新建公告' }))
    await waitFor(() =>
      expect(consoleApi.createBulletin).toHaveBeenCalledWith(7, {
        title: '开赛', body: '五分钟后开始', severity: 'info', published: false,
      }),
    )
    await waitFor(() => expect(vi.mocked(consoleApi.bulletins).mock.calls.length).toBeGreaterThan(1))

    fireEvent.click(screen.getByRole('button', { name: '发布' }))
    await waitFor(() => expect(consoleApi.publishBulletin).toHaveBeenCalledWith(7, 1))

    fireEvent.click(screen.getByRole('button', { name: '删除' }))
    expect(confirm).toHaveBeenCalledWith('确定删除该公告吗？')
    await waitFor(() => expect(consoleApi.deleteBulletin).toHaveBeenCalledWith(7, 1))
  })

  it('skips the bulletin delete when the confirmation is cancelled', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
    vi.mocked(consoleApi.bulletins).mockResolvedValue({ bulletins: [draftBulletin] })
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: '删除' }))
    expect(confirm).toHaveBeenCalledWith('确定删除该公告吗？')
    expect(consoleApi.deleteBulletin).not.toHaveBeenCalled()
  })

  it('surfaces bulletin write failures and keeps the form', async () => {
    vi.mocked(consoleApi.createBulletin).mockRejectedValue(new Error('公告创建失败'))
    renderPage()
    await screen.findByText('还没有公告。')
    fireEvent.change(screen.getByLabelText('标题'), { target: { value: '开赛' } })
    fireEvent.change(screen.getByLabelText('内容'), { target: { value: '五分钟后开始' } })
    fireEvent.click(screen.getByRole('button', { name: '新建公告' }))
    expect(await screen.findByText('公告创建失败')).toBeInTheDocument()
    expect(screen.getByLabelText('标题')).toHaveValue('开赛')
    expect(screen.getByLabelText('内容')).toHaveValue('五分钟后开始')
  })

  it('shows bulletins read-only to referees', async () => {
    auth.role = 'referee'
    vi.mocked(consoleApi.bulletins).mockResolvedValue({ bulletins: [draftBulletin] })
    renderPage()
    expect(await screen.findByText('维护通知')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '新建公告' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '发布' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '编辑' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '删除' })).not.toBeInTheDocument()
  })

  it('shows the overview failure with a retry and keeps the matrix and rounds', async () => {
    vi.mocked(consoleApi.overview).mockRejectedValue(new Error('总览加载失败'))
    auth.status = 'finished'
    vi.mocked(consoleApi.rounds).mockResolvedValue({ rounds: [settledRound] })
    renderPage()
    expect(await screen.findByText('总览加载失败')).toBeInTheDocument()
    expect(screen.getByText('实例矩阵')).toBeInTheDocument()
    // The round panel drives its state from the event fallback, not overview.
    expect(await screen.findByRole('button', { name: /重算/ })).toBeInTheDocument()
    const callsBefore = vi.mocked(consoleApi.overview).mock.calls.length
    fireEvent.click(screen.getByRole('button', { name: '重试' }))
    await waitFor(() =>
      expect(vi.mocked(consoleApi.overview).mock.calls.length).toBeGreaterThan(callsBefore),
    )
  })

  it('shows a gamebox fetch failure instead of claiming there are no instances', async () => {
    vi.mocked(consoleApi.gameboxes).mockRejectedValue(new Error('实例加载失败'))
    renderPage()
    expect(await screen.findByText('实例加载失败')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '重试' })).toBeInTheDocument()
    expect(screen.queryByText('还没有实例。')).not.toBeInTheDocument()
  })

  it('merges websocket-only gameboxes into the matrix', async () => {
    vi.mocked(consoleApi.gameboxes).mockResolvedValue({ gameboxes: [blueBox], counts: {} })
    renderPage()
    expect(await screen.findByTestId('cell-1-10')).toBeInTheDocument()
    await waitFor(() => expect(realtime.handler).not.toBeNull())
    act(() => {
      realtime.handler!({
        type: 'snapshot', topic: 'gameboxes', seq: 1, at: '',
        data: {
          gameboxes: [
            {
              id: 9, team_id: 1, team_name: 'Blue', target_id: 10,
              target_name: 'shop', status: 'stopped',
            },
            {
              id: 11, team_id: 2, team_name: 'Red', target_id: 10,
              target_name: 'shop', status: 'running',
            },
          ],
          checks: [{ gamebox_id: 11, status: 'down', checked_at: '' }],
        },
      })
    })
    const liveCell = await screen.findByTestId('cell-1-10')
    expect(liveCell.getAttribute('aria-label')).toContain('stopped')
    const wsOnlyCell = await screen.findByTestId('cell-2-10')
    expect(wsOnlyCell.getAttribute('aria-label')).toContain('Red')
    expect(wsOnlyCell.getAttribute('aria-label')).toContain('宕机')
  })

  it('drops SSH credentials when the live status leaves running', async () => {
    vi.mocked(consoleApi.gameboxes).mockResolvedValue({
      gameboxes: [
        {
          ...blueBox,
          ssh: { host: '10.0.0.5', port: 2222, username: 'root', password: 's3cret' },
        },
      ],
      counts: {},
    })
    renderPage()
    expect(await screen.findByText('密码 s3cret')).toBeInTheDocument()
    await waitFor(() => expect(realtime.handler).not.toBeNull())
    act(() => {
      realtime.handler!({
        type: 'snapshot', topic: 'gameboxes', seq: 2, at: '',
        data: {
          gameboxes: [
            { id: 9, team_id: 1, team_name: 'Blue', target_id: 10, target_name: 'shop', status: 'stopped' },
          ],
          checks: [],
        },
      })
    })
    await waitFor(() => expect(screen.queryByText('密码 s3cret')).not.toBeInTheDocument())
  })

  it('refetches rounds when the live round changes over the socket', async () => {
    vi.mocked(consoleApi.rounds).mockResolvedValue({ rounds: [runningRound] })
    renderPage()
    await waitFor(() => expect(consoleApi.rounds).toHaveBeenCalled())
    const callsBefore = vi.mocked(consoleApi.rounds).mock.calls.length
    await waitFor(() => expect(realtime.handler).not.toBeNull())
    act(() => {
      realtime.handler!({
        type: 'snapshot', topic: 'round', seq: 1, at: '',
        data: {
          event_status: 'running',
          round: { id: 3, seq: 4, status: 'running', started_at: null, ended_at: null, paused_at: null },
        },
      })
    })
    await waitFor(() => expect(vi.mocked(consoleApi.rounds).mock.calls.length).toBeGreaterThan(callsBefore))
  })
})
