import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { act, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@/lib/api'
import { playerApi } from '@/lib/player'
import type { RealtimeMessage } from '@/lib/types'
import { PlayScoreboardPage } from './PlayScoreboardPage'

vi.mock('@/lib/auth', () => ({
  useMe: () => ({
    isSuccess: true,
    data: { user: { id: 1, username: 'player', role: 'user' }, csrf_token: '' },
  }),
}))
vi.mock('@/lib/player', () => ({ playerApi: { event: vi.fn(), team: vi.fn() } }))

vi.mock('@tanstack/react-router', () => ({
  Link: ({ to, children }: { to: string; children: ReactNode }) => (
    <a href={to}>{children}</a>
  ),
  useNavigate: () => () => {},
}))

class FakeSocket {
  static instances: FakeSocket[] = []
  url: string
  onopen: (() => void) | null = null
  onmessage: ((event: { data: string }) => void) | null = null
  onclose: (() => void) | null = null
  onerror: (() => void) | null = null
  constructor(url: string) {
    this.url = url
    FakeSocket.instances.push(this)
  }
  close() {}
  emit(msg: RealtimeMessage) {
    this.onmessage?.({ data: JSON.stringify(msg) })
  }
}

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <PlayScoreboardPage />
    </QueryClientProvider>,
  )
}

describe('PlayScoreboardPage', () => {
  beforeEach(() => {
    FakeSocket.instances = []
    vi.stubGlobal('WebSocket', FakeSocket)
    vi.mocked(playerApi.event).mockResolvedValue({
      id: 7, name: 'Demo', status: 'running', round_duration_seconds: 300,
      rules: {}, flag_format: 'flag', description: '',
      registration_mode: 'closed', start_at: null, end_at: null,
    } as never)
    vi.mocked(playerApi.team).mockResolvedValue({
      team: { id: 1, name: 'Blue', status: 'approved', invite_code: 'inv', member_count: 1 },
    } as never)
  })

  it('renders the live scoreboard and round from the websocket', async () => {
    renderPage()
    await waitFor(() => expect(FakeSocket.instances).toHaveLength(1))
    const socket = FakeSocket.instances[0]!
    expect(socket.url).toContain('event_id=7')
    expect(socket.url).toContain('scoreboard%2Cround%2Cbulletins')
    expect(socket.url).not.toContain('gameboxes')
    act(() => {
      socket.onopen?.()
      socket.emit({
        type: 'snapshot', topic: 'scoreboard', seq: 1, at: '',
        data: {
          round_seq: 2, mode: 'fixed',
          scores: [{ team_id: 1, team_name: 'Blue', live_attack: 100, live_total: 1100, rank: 1 }],
          history: [],
        },
      })
      socket.emit({
        type: 'snapshot', topic: 'round', seq: 1, at: '',
        data: {
          event_status: 'running',
          round: { id: 2, seq: 2, status: 'running', started_at: null, ended_at: null, paused_at: null },
        },
      })
    })
    expect(await screen.findByText('Blue')).toBeInTheDocument()
    expect(screen.getByText('1100')).toBeInTheDocument()
    expect(screen.getByText(/第 2 回合/)).toBeInTheDocument()
  })

  it('shows the event error with a retry button instead of the no-event message', async () => {
    vi.mocked(playerApi.event).mockRejectedValue(new ApiError(500, 'internal', '服务器错误'))
    renderPage()
    expect(await screen.findByText('服务器错误')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '重试' })).toBeInTheDocument()
    expect(screen.queryByText('当前没有可参与的赛事。')).not.toBeInTheDocument()
  })

  it('asks team-less users to join a team before subscribing', async () => {
    vi.mocked(playerApi.team).mockResolvedValue({ team: null })
    renderPage()
    expect(await screen.findByText('加入队伍后才能订阅实时榜单。')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: '前往我的队伍' })).toHaveAttribute('href', '/play/team')
    expect(screen.queryByText('加载中…')).not.toBeInTheDocument()
    expect(FakeSocket.instances).toHaveLength(0)
  })
})
