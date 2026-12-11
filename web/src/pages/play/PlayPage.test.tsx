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
        {
          id: 9, target_name: 'shop', host_port: 31001, status: 'running', flag: 'flag{own}',
          ssh: { host: '10.0.0.5', port: 2222, username: 'root', password: 's3cret-pass' },
        },
      ],
    })
    vi.mocked(playerApi.submissions).mockResolvedValue({ submissions: [] })
    vi.mocked(playerApi.bulletins).mockResolvedValue({ bulletins: [] })
  })

  it('shows own gamebox, flag and submits a captured flag', async () => {
    vi.mocked(playerApi.submit).mockResolvedValue({ accepted: true, points: 50, round_seq: 1 })
    renderPage()
    expect(await screen.findByText('shop')).toBeInTheDocument()
    expect(screen.getByText(/赛事 进行中/)).toBeInTheDocument()
    expect(screen.getByText('flag{own}')).toBeInTheDocument()
    expect(screen.getByText('SSH root@10.0.0.5 -p 2222')).toBeInTheDocument()
    expect(screen.getByText('密码 s3cret-pass')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('提交 Flag'), { target: { value: 'flag{captured}' } })
    fireEvent.click(screen.getByRole('button', { name: '提交' }))
    await waitFor(() => expect(playerApi.submit).toHaveBeenCalledWith('flag{captured}'))
    expect(await screen.findByText(/得分 \+50/)).toBeInTheDocument()
  })

  it('copies the SSH command and password from the player card', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true,
    })
    renderPage()
    await screen.findByText('SSH root@10.0.0.5 -p 2222')

    fireEvent.click(screen.getByRole('button', { name: '复制 SSH 命令' }))
    fireEvent.click(screen.getByRole('button', { name: '复制 SSH 密码' }))

    expect(writeText).toHaveBeenCalledWith('ssh root@10.0.0.5 -p 2222')
    expect(writeText).toHaveBeenCalledWith('s3cret-pass')
  })

  it('does not render an SSH block when the box has no credentials', async () => {
    vi.mocked(playerApi.gameboxes).mockResolvedValue({
      gameboxes: [{ id: 9, target_name: 'shop', host_port: 31001, status: 'running' }],
    })
    renderPage()
    expect(await screen.findByText('shop')).toBeInTheDocument()
    expect(screen.queryByText(/^SSH /)).toBeNull()
    expect(screen.queryByText(/^密码 /)).toBeNull()
  })

  it('shows the backend message when rate limited', async () => {
    vi.mocked(playerApi.submit).mockRejectedValue(new ApiError(429, 'rate_limited', '提交过于频繁'))
    renderPage()
    fireEvent.change(await screen.findByLabelText('提交 Flag'), { target: { value: 'flag{x}' } })
    fireEvent.click(screen.getByRole('button', { name: '提交' }))
    expect(await screen.findByText('提交过于频繁')).toBeInTheDocument()
  })

  it('points a team-less player at the team page without an admin entry', async () => {
    vi.mocked(playerApi.team).mockResolvedValue({ team: null })
    renderPage()
    expect(await screen.findByText('先去创建或加入队伍')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: '先去创建或加入队伍' })).toHaveAttribute(
      'href',
      '/play/team',
    )
    expect(screen.queryByRole('link', { name: '请前往控制台' })).toBeNull()
    expect(screen.queryByRole('link', { name: '控制台' })).toBeNull()
  })

  it('shows an error and retry when the team request fails', async () => {
    vi.mocked(playerApi.team).mockRejectedValue(new ApiError(500, 'internal', '服务器错误'))
    renderPage()
    expect(await screen.findByText('服务器错误')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '重试' })).toBeInTheDocument()
    expect(screen.queryByText('你还没有队伍。')).toBeNull()
  })

  it('shows an error and retry when the event request fails', async () => {
    vi.mocked(playerApi.event).mockRejectedValue(new ApiError(500, 'internal', '服务器错误'))
    renderPage()
    expect(await screen.findByText('服务器错误')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '重试' })).toBeInTheDocument()
    expect(screen.queryByText('当前没有可参与的赛事，请等待主办方开放报名。')).toBeNull()
  })

  it('treats a 404 event as no event', async () => {
    vi.mocked(playerApi.event).mockRejectedValue(new ApiError(404, 'no_event', '没有赛事'))
    renderPage()
    expect(await screen.findByText('当前没有可参与的赛事，请等待主办方开放报名。')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '重试' })).toBeNull()
  })

  it('blocks submission while the team is pending', async () => {
    vi.mocked(playerApi.team).mockResolvedValue({
      team: { id: 1, name: 'Blue', status: 'pending', invite_code: 'inv', member_count: 1 },
    } as never)
    renderPage()
    expect(await screen.findByText('队伍尚未通过审核，暂时不能提交 Flag。')).toBeInTheDocument()
    expect(screen.getByText('待审核')).toBeInTheDocument()
    expect(screen.queryByText('提交 Flag')).toBeNull()
    expect(screen.queryByText('批量提交')).toBeNull()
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

  it('keeps only the rejected lines in the batch text and labels each line', async () => {
    vi.mocked(playerApi.submitBatch).mockResolvedValue({
      results: [
        { accepted: true, points: 50, round_seq: 1 },
        { accepted: false, points: 0, round_seq: 1, code: 'not_found', message: 'Flag 不存在' },
      ],
    })
    renderPage()
    const textarea = await screen.findByLabelText('批量提交')
    fireEvent.change(textarea, { target: { value: 'flag{a}\nflag{b}' } })
    fireEvent.click(screen.getByRole('button', { name: '批量提交' }))
    await waitFor(() =>
      expect(playerApi.submitBatch).toHaveBeenCalledWith(['flag{a}', 'flag{b}']),
    )
    const items = await screen.findAllByRole('listitem')
    expect(items[1]).toHaveTextContent('第 2 条（与输入顺序一致）：Flag 不存在')
    expect(screen.getByText('结果按输入顺序排列，第 N 条对应第 N 个 Flag。')).toBeInTheDocument()
    await waitFor(() => expect(textarea).toHaveValue('flag{b}'))
  })

  it('clears the batch text when every result was accepted', async () => {
    vi.mocked(playerApi.submitBatch).mockResolvedValue({
      results: [
        { accepted: true, points: 50, round_seq: 1 },
        { accepted: true, points: 50, round_seq: 1 },
      ],
    })
    renderPage()
    const textarea = await screen.findByLabelText('批量提交')
    fireEvent.change(textarea, { target: { value: 'flag{a}\nflag{b}' } })
    fireEvent.click(screen.getByRole('button', { name: '批量提交' }))
    await waitFor(() => expect(textarea).toHaveValue(''))
  })

  it('does not offer self reset when the rules disable it', async () => {
    renderPage()
    expect(await screen.findByText('shop')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '重置我的 shop' })).toBeNull()
  })

  it('offers self reset only when the rules allow it', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true)
    vi.mocked(playerApi.event).mockResolvedValue({
      ...event,
      rules: { show_own_flag: true, self_reset: 'cooldown' },
    } as never)
    vi.mocked(playerApi.selfReset).mockResolvedValue({ gamebox_id: 9, host_port: 31001, port_changed: false })
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: '重置我的 shop' }))
    expect(confirm).toHaveBeenCalledWith('确定重置该实例吗？当前回合的 Flag 会失效。')
    await waitFor(() => expect(playerApi.selfReset).toHaveBeenCalledWith(9))
  })

  it('skips self reset when the confirmation is cancelled', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
    vi.mocked(playerApi.event).mockResolvedValue({
      ...event,
      rules: { show_own_flag: true, self_reset: 'cooldown' },
    } as never)
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: '重置我的 shop' }))
    expect(confirm).toHaveBeenCalledWith('确定重置该实例吗？当前回合的 Flag 会失效。')
    expect(playerApi.selfReset).not.toHaveBeenCalled()
  })

  it('shows a not-live notice and hides submissions outside the event window', async () => {
    vi.mocked(playerApi.event).mockResolvedValue({
      ...event,
      status: 'ready',
      rules: { show_own_flag: true, self_reset: 'cooldown' },
    } as never)
    renderPage()
    expect(await screen.findByText('比赛未开始或已结束，暂不能提交。')).toBeInTheDocument()
    expect(screen.queryByLabelText('提交 Flag')).not.toBeInTheDocument()
    expect(screen.queryByLabelText('批量提交')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '重置我的 shop' })).not.toBeInTheDocument()
  })

  it('marks a rejected team as rejected instead of pending review', async () => {
    vi.mocked(playerApi.team).mockResolvedValue({
      team: { id: 1, name: 'Blue', status: 'rejected', invite_code: 'inv', member_count: 1 },
    } as never)
    renderPage()
    expect(await screen.findByText('队伍已被拒绝，不能提交 Flag。')).toBeInTheDocument()
    expect(screen.getByText('已拒绝')).toBeInTheDocument()
    expect(screen.queryByText('待审核')).not.toBeInTheDocument()
  })

  it('clears the previous result when a new submit fails', async () => {
    vi.mocked(playerApi.submit).mockResolvedValueOnce({ accepted: true, points: 50, round_seq: 1 })
    renderPage()
    const input = await screen.findByLabelText('提交 Flag')
    fireEvent.change(input, { target: { value: 'flag{a}' } })
    fireEvent.click(screen.getByRole('button', { name: '提交' }))
    expect(await screen.findByText(/得分 \+50/)).toBeInTheDocument()

    vi.mocked(playerApi.submit).mockRejectedValueOnce(
      new ApiError(429, 'rate_limited', '提交过于频繁'),
    )
    fireEvent.change(input, { target: { value: 'flag{b}' } })
    fireEvent.click(screen.getByRole('button', { name: '提交' }))
    expect(await screen.findByText('提交过于频繁')).toBeInTheDocument()
    expect(screen.queryByText(/得分 \+50/)).toBeNull()
  })
})
