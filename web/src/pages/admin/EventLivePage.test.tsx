import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { consoleApi } from '@/lib/console'
import type { GameboxView, RealtimeMessage } from '@/lib/types'
import { EventLivePage } from './EventLivePage'

const realtime = vi.hoisted(() => ({
  handler: null as ((msg: RealtimeMessage) => void) | null,
  connects: 0,
  wsArg: null as { id: number; topics: string[] } | null,
}))
const auth = vi.hoisted(() => ({ role: 'admin' as 'admin' | 'referee' | 'none' }))

vi.mock('@tanstack/react-router', () => ({
  useParams: () => ({ eventId: '7' }),
}))
vi.mock('@/lib/eventRole', () => ({
  useEventRole: () => ({ role: auth.role, isLoading: false }),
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
    bulletins: vi.fn(),
    createBulletin: vi.fn(),
    updateBulletin: vi.fn(),
    publishBulletin: vi.fn(),
    deleteBulletin: vi.fn(),
  },
}))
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

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <EventLivePage />
    </QueryClientProvider>,
  )
}

describe('EventLivePage', () => {
  beforeEach(() => {
    cleanup()
    auth.role = 'admin'
    realtime.handler = null
    realtime.connects = 0
    realtime.wsArg = null
    vi.clearAllMocks()
    vi.mocked(consoleApi.overview).mockResolvedValue({
      overview: {
        event_id: 7, event_status: 'running',
        round: { id: 2, seq: 3, status: 'running', started_at: null, ended_at: null, paused_at: null },
        gameboxes: { pending: 0, creating: 0, running: 5, stopped: 1, error: 0, removed: 0, total: 6 },
        checks: { ok: 4, mumble: 1, down: 1, error: 0, total: 6 },
        submissions: { total: 42, last_minute: 3 },
      },
    })
    vi.mocked(consoleApi.gameboxes).mockResolvedValue({ gameboxes: [], counts: {} })
    vi.mocked(consoleApi.rounds).mockResolvedValue({ rounds: [] })
    vi.mocked(consoleApi.adjustments).mockResolvedValue({ adjustments: [] })
    vi.mocked(consoleApi.bulletins).mockResolvedValue({ bulletins: [] })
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

  it('lets referees operate the console with a role badge', async () => {
    auth.role = 'referee'
    renderPage()
    expect(await screen.findByText(/· 裁判/)).toBeInTheDocument()
    expect(screen.getByText('裁判')).toBeInTheDocument()
    expect(screen.queryByText(/只读/)).toBeNull()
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
})
