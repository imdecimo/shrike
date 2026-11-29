import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { consoleApi } from '@/lib/console'
import type { RealtimeMessage } from '@/lib/types'
import { EventLivePage } from './EventLivePage'

const realtime = vi.hoisted(() => ({
  handler: null as ((msg: RealtimeMessage) => void) | null,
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
  wsURL: () => '/api/ws?event_id=7&topics=all',
  connectRealtime: ({ onMessage }: { onMessage: (msg: RealtimeMessage) => void }) => {
    realtime.handler = onMessage
    return { close: () => {} }
  },
}))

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
    auth.role = 'admin'
    realtime.handler = null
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

  it('blocks non-staff and marks referees read-only', async () => {
    auth.role = 'none'
    const first = renderPage()
    expect(await screen.findByText('无权访问')).toBeInTheDocument()
    first.unmount()

    auth.role = 'referee'
    renderPage()
    expect(await screen.findByText(/只读（referee）/)).toBeInTheDocument()
  })
})
