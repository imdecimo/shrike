import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/lib/api'
import type { RealtimeMessage } from '@/lib/types'
import { ScreenPage } from './ScreenPage'

vi.mock('@/lib/api', () => ({ api: vi.fn() }))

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
      <ScreenPage />
    </QueryClientProvider>,
  )
}

describe('ScreenPage', () => {
  beforeEach(() => {
    window.history.pushState({}, '', '/screen?token=tok')
    FakeSocket.instances = []
    vi.stubGlobal('WebSocket', FakeSocket)
    vi.mocked(api).mockResolvedValue({
      event_id: 1,
      name: 'Demo CTF',
      status: 'running',
      round_duration_seconds: 300,
      topics: ['scoreboard', 'gameboxes', 'submissions', 'bulletins', 'round'],
    })
  })
  afterEach(() => {
    cleanup()
    vi.unstubAllGlobals()
    vi.clearAllMocks()
  })

  it('renders snapshots from the websocket', async () => {
    renderPage()
    expect(await screen.findByTestId('screen')).toBeInTheDocument()
    expect(screen.getByText('Demo CTF')).toBeInTheDocument()
    await waitFor(() => expect(FakeSocket.instances).toHaveLength(1))
    const socket = FakeSocket.instances[0]!
    expect(socket.url).toContain('token=tok')
    act(() => {
      socket.onopen?.()
      socket.emit({
        type: 'snapshot',
        topic: 'scoreboard',
        seq: 1,
        at: '',
        data: {
          round_seq: 1,
          mode: 'fixed',
          scores: [{ team_id: 1, team_name: 'Blue', live_attack: 100, live_total: 1100, rank: 1 }],
          history: [{ round_seq: 1, team_id: 1, cumulative_total: 1100 }],
        },
      })
      socket.emit({
        type: 'snapshot',
        topic: 'round',
        seq: 1,
        at: '',
        data: {
          event_status: 'running',
          round: {
            id: 1,
            seq: 1,
            status: 'running',
            started_at: null,
            ended_at: null,
            paused_at: null,
          },
        },
      })
      socket.emit({
        type: 'snapshot',
        topic: 'bulletins',
        seq: 1,
        at: '',
        data: {
          bulletins: [
            { id: 1, title: '维护通知', body: '十分钟后开始', severity: 'warning', published_at: '' },
          ],
        },
      })
    })
    expect(await screen.findByTestId('score-row-1')).toHaveTextContent('Blue')
    expect(screen.getByText('维护通知')).toBeInTheDocument()
    expect(screen.getByText('open')).toBeInTheDocument()
  })

  it('shows an error without a token', () => {
    window.history.pushState({}, '', '/screen')
    renderPage()
    expect(screen.getByText(/缺少大屏凭证/)).toBeInTheDocument()
  })
})
