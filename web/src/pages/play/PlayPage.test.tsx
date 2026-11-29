import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  Outlet,
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from '@tanstack/react-router'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@/lib/api'
import { playerApi } from '@/lib/player'
import { PlayPage } from './PlayPage'

afterEach(() => {
  cleanup()
})

vi.mock('@/lib/auth', () => ({
  useMe: () => ({
    isSuccess: true,
    data: { user: { id: 1, username: 'player', role: 'user' }, csrf_token: '' },
  }),
}))
vi.mock('@/lib/player', () => ({
  playerApi: {
    event: vi.fn(), team: vi.fn(), gameboxes: vi.fn(),
    submit: vi.fn(), submitBatch: vi.fn(), selfReset: vi.fn(),
    submissions: vi.fn(), bulletins: vi.fn(),
  },
}))

const event = {
  id: 7, name: 'Demo', description: '', status: 'running',
  registration_mode: 'open_approval', start_at: null, end_at: null,
  round_duration_seconds: 300, rules: { show_own_flag: true }, flag_format: 'flag',
}

function renderPage() {
  const rootRoute = createRootRoute({ component: Outlet })
  const playRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/play',
    component: PlayPage,
  })
  const teamRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/play/team',
    component: () => <p>我的队伍</p>,
  })
  const router = createRouter({
    routeTree: rootRoute.addChildren([playRoute, teamRoute]),
    history: createMemoryHistory({ initialEntries: ['/play'] }),
    scrollRestoration: false,
  })
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
}

describe('PlayPage', () => {
  beforeEach(() => {
    vi.mocked(playerApi.event).mockResolvedValue(event as never)
    vi.mocked(playerApi.team).mockResolvedValue({
      team: { id: 1, name: 'Blue', status: 'approved', invite_code: 'inv', member_count: 1 },
    } as never)
    vi.mocked(playerApi.gameboxes).mockResolvedValue({
      gameboxes: [
        { id: 9, target_name: 'shop', host_port: 31001, status: 'running', flag: 'flag{own}' },
      ],
    })
    vi.mocked(playerApi.submissions).mockResolvedValue({ submissions: [] })
    vi.mocked(playerApi.bulletins).mockResolvedValue({ bulletins: [] })
  })

  it('shows own gamebox, flag and submits a captured flag', async () => {
    vi.mocked(playerApi.submit).mockResolvedValue({ accepted: true, points: 50, round_seq: 1 })
    renderPage()
    expect(await screen.findByText('shop')).toBeInTheDocument()
    expect(screen.getByText('flag{own}')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('提交 Flag'), { target: { value: 'flag{captured}' } })
    fireEvent.click(screen.getByRole('button', { name: '提交' }))
    await waitFor(() => expect(playerApi.submit).toHaveBeenCalledWith('flag{captured}'))
    expect(await screen.findByText(/得分 \+50/)).toBeInTheDocument()
  })

  it('shows the backend message when rate limited', async () => {
    vi.mocked(playerApi.submit).mockRejectedValue(new ApiError(429, 'rate_limited', '提交过于频繁'))
    renderPage()
    fireEvent.change(await screen.findByLabelText('提交 Flag'), { target: { value: 'flag{x}' } })
    fireEvent.click(screen.getByRole('button', { name: '提交' }))
    expect(await screen.findByText('提交过于频繁')).toBeInTheDocument()
  })

  it('points a team-less player at the team page', async () => {
    vi.mocked(playerApi.team).mockResolvedValue({ team: null })
    renderPage()
    expect(await screen.findByText('先去创建或加入队伍')).toBeInTheDocument()
  })

  it('submits a batch and shows per-line results', async () => {
    vi.mocked(playerApi.submitBatch).mockResolvedValue({
      results: [
        { accepted: true, points: 50, round_seq: 1 },
        { accepted: false, points: 0, round_seq: 1, code: 'not_found', message: 'Flag 不存在' },
      ],
    })
    renderPage()
    fireEvent.change(await screen.findByLabelText('批量提交'), {
      target: { value: 'flag{a}\nflag{b}' },
    })
    fireEvent.click(screen.getByRole('button', { name: '批量提交' }))
    await waitFor(() =>
      expect(playerApi.submitBatch).toHaveBeenCalledWith(['flag{a}', 'flag{b}']),
    )
    expect(await screen.findByText('Flag 不存在')).toBeInTheDocument()
  })

  it('offers self reset only when the rules allow it', async () => {
    vi.mocked(playerApi.event).mockResolvedValue({
      ...event,
      rules: { show_own_flag: true, self_reset: 'cooldown' },
    } as never)
    vi.mocked(playerApi.selfReset).mockResolvedValue({ gamebox_id: 9, host_port: 31001, port_changed: false })
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: '重置我的 shop' }))
    await waitFor(() => expect(playerApi.selfReset).toHaveBeenCalledWith(9))
  })
})
