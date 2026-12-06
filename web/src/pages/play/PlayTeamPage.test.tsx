import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@/lib/api'
import { playerApi } from '@/lib/player'
import { PlayTeamPage } from './PlayTeamPage'

const auth = vi.hoisted(() => ({
  me: {
    isSuccess: true,
    data: { user: { id: 1, username: 'player', role: 'user' }, csrf_token: '' },
  },
}))

afterEach(() => {
  cleanup()
})

vi.mock('@/lib/auth', () => ({
  useMe: () => auth.me,
}))

vi.mock('@/lib/player', () => ({
  playerApi: {
    event: vi.fn(),
    team: vi.fn(),
    createTeam: vi.fn(),
    joinTeam: vi.fn(),
    members: vi.fn(),
    rename: vi.fn(),
    removeMember: vi.fn(),
  },
}))

const event = {
  id: 7, name: 'Demo', description: '', status: 'registration',
  registration_mode: 'open_approval', start_at: null, end_at: null,
  round_duration_seconds: 300, rules: {}, flag_format: 'flag',
}

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <PlayTeamPage />
    </QueryClientProvider>,
  )
}

describe('PlayTeamPage', () => {
  beforeEach(() => {
    auth.me = {
      isSuccess: true,
      data: { user: { id: 1, username: 'player', role: 'user' }, csrf_token: '' },
    }
    vi.mocked(playerApi.event).mockResolvedValue(event as never)
    vi.mocked(playerApi.team).mockResolvedValue({ team: null })
    vi.mocked(playerApi.members).mockResolvedValue({ members: [] })
  })

  it('creates a team during registration', async () => {
    vi.mocked(playerApi.createTeam).mockResolvedValue({ id: 1, name: 'Blue' } as never)
    renderPage()
    expect(await screen.findByText('创建队伍')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('队名'), { target: { value: 'Blue' } })
    fireEvent.change(screen.getByLabelText('单位/学校'), { target: { value: 'ACME' } })
    fireEvent.click(screen.getByRole('button', { name: '创建队伍' }))
    await waitFor(() =>
      expect(playerApi.createTeam).toHaveBeenCalledWith(7, 'Blue', 'ACME'),
    )
  })

  it('joins a team with an invite code', async () => {
    vi.mocked(playerApi.joinTeam).mockResolvedValue({ id: 2, name: 'Red' } as never)
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: '加入队伍' }))
    fireEvent.change(screen.getByLabelText('邀请码'), { target: { value: 'inv-123' } })
    fireEvent.click(screen.getByRole('button', { name: '确认加入' }))
    await waitFor(() => expect(playerApi.joinTeam).toHaveBeenCalledWith('inv-123'))
  })

  it('shows members and lets the captain remove one', async () => {
    vi.mocked(playerApi.team).mockResolvedValue({
      team: { id: 1, name: 'Blue', status: 'approved', invite_code: 'inv-blue', member_count: 2 },
    } as never)
    vi.mocked(playerApi.members).mockResolvedValue({
      members: [
        { user_id: 1, username: 'player', role: 'captain', avatar_url: null },
        { user_id: 2, username: 'mate', role: 'member', avatar_url: '/uploads/avatars/m.png' },
      ],
    })
    vi.mocked(playerApi.removeMember).mockResolvedValue(undefined)
    renderPage()
    expect(await screen.findByText('mate')).toBeInTheDocument()
    expect(screen.getByRole('img', { name: 'mate 的头像' })).toHaveAttribute('src', '/uploads/avatars/m.png')
    expect(screen.queryByRole('img', { name: 'player 的头像' })).not.toBeInTheDocument()
    expect(screen.getByText('P')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '移除 mate' }))
    await waitFor(() => expect(playerApi.removeMember).toHaveBeenCalledWith(1, 2))
  })

  it('hides captain controls from a regular member', async () => {
    auth.me = {
      isSuccess: true,
      data: { user: { id: 2, username: 'mate', role: 'user' }, csrf_token: '' },
    }
    vi.mocked(playerApi.team).mockResolvedValue({
      team: { id: 1, name: 'Blue', status: 'approved', invite_code: 'inv-blue', member_count: 2 },
    } as never)
    vi.mocked(playerApi.members).mockResolvedValue({
      members: [
        { user_id: 1, username: 'cap', role: 'captain' },
        { user_id: 2, username: 'mate', role: 'member' },
      ],
    })
    renderPage()
    expect(await screen.findByText('cap')).toBeInTheDocument()
    expect(screen.queryByText('修改资料')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '移除 cap' })).not.toBeInTheDocument()
  })

  it('lets the captain rename the team, including clearing affiliation', async () => {
    vi.mocked(playerApi.team).mockResolvedValue({
      team: { id: 1, name: 'Blue', affiliation: 'ACME', status: 'approved', invite_code: 'inv-blue', member_count: 1 },
    } as never)
    vi.mocked(playerApi.members).mockResolvedValue({
      members: [{ user_id: 1, username: 'player', role: 'captain' }],
    })
    vi.mocked(playerApi.rename).mockResolvedValue({ id: 1, name: 'Blue2' } as never)
    renderPage()
    expect(await screen.findByText('修改资料')).toBeInTheDocument()
    expect(screen.getByLabelText('队名')).toHaveValue('Blue')
    expect(screen.getByLabelText('单位/学校')).toHaveValue('ACME')
    fireEvent.change(screen.getByLabelText('队名'), { target: { value: '' } })
    expect(screen.getByLabelText('队名')).toHaveValue('')
    fireEvent.change(screen.getByLabelText('队名'), { target: { value: 'Blue2' } })
    fireEvent.change(screen.getByLabelText('单位/学校'), { target: { value: '' } })
    expect(screen.getByLabelText('单位/学校')).toHaveValue('')
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(playerApi.rename).toHaveBeenCalledWith(1, 'Blue2', ''))
  })

  it('hides create/join actions once registration closes', async () => {
    vi.mocked(playerApi.event).mockResolvedValue({ ...event, status: 'running' } as never)
    renderPage()
    expect(await screen.findByText('赛事已进入 running，当前不能创建或加入队伍。')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '新建队伍' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '加入队伍' })).not.toBeInTheDocument()
  })

  it('hides create/join when registration mode is closed', async () => {
    vi.mocked(playerApi.event).mockResolvedValue({ ...event, registration_mode: 'closed' } as never)
    renderPage()
    expect(await screen.findByText('赛事当前未开放报名，无法创建或加入队伍。')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '新建队伍' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '加入队伍' })).not.toBeInTheDocument()
  })

  it('hides captain controls once registration closes', async () => {
    vi.mocked(playerApi.event).mockResolvedValue({ ...event, status: 'running' } as never)
    vi.mocked(playerApi.team).mockResolvedValue({
      team: { id: 1, name: 'Blue', status: 'approved', invite_code: 'inv-blue', member_count: 2 },
    } as never)
    vi.mocked(playerApi.members).mockResolvedValue({
      members: [
        { user_id: 1, username: 'player', role: 'captain' },
        { user_id: 2, username: 'mate', role: 'member' },
      ],
    })
    renderPage()
    expect(await screen.findByText('mate')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '移除 mate' })).not.toBeInTheDocument()
    expect(screen.queryByText('修改资料')).not.toBeInTheDocument()
  })

  it('shows the event error with a retry instead of the no-event message', async () => {
    vi.mocked(playerApi.event).mockRejectedValue(new ApiError(500, 'internal', '服务器错误'))
    renderPage()
    expect(await screen.findByText('服务器错误')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '重试' })).toBeInTheDocument()
    expect(screen.queryByText('当前没有可参与的赛事。')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '创建队伍' })).not.toBeInTheDocument()
  })

  it('treats a 404 event as no event', async () => {
    vi.mocked(playerApi.event).mockRejectedValue(new ApiError(404, 'no_event', '没有赛事'))
    renderPage()
    expect(await screen.findByText('当前没有可参与的赛事。')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '重试' })).not.toBeInTheDocument()
  })

  it('shows a team error with a retry instead of the create/join form', async () => {
    vi.mocked(playerApi.team).mockRejectedValue(new ApiError(500, 'internal', '服务器错误'))
    renderPage()
    expect(await screen.findByText('服务器错误')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '重试' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '创建队伍' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '加入队伍' })).not.toBeInTheDocument()
  })
})
