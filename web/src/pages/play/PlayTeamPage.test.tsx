import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { playerApi } from '@/lib/player'
import { PlayTeamPage } from './PlayTeamPage'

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
        { user_id: 1, username: 'player', role: 'captain' },
        { user_id: 2, username: 'mate', role: 'member' },
      ],
    })
    vi.mocked(playerApi.removeMember).mockResolvedValue(undefined)
    renderPage()
    expect(await screen.findByText('mate')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '移除 mate' }))
    await waitFor(() => expect(playerApi.removeMember).toHaveBeenCalledWith(1, 2))
  })

  it('hides create/join actions once registration closes', async () => {
    vi.mocked(playerApi.event).mockResolvedValue({ ...event, status: 'running' } as never)
    renderPage()
    expect(await screen.findByText('赛事已进入 running，当前不能创建或加入队伍。')).toBeInTheDocument()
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
})
