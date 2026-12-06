import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { UsersPage } from './UsersPage'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

const USERS = [
  {
    id: 1,
    username: 'root',
    role: 'platform_admin',
    disabled: false,
    avatar_url: null,
    created_at: '2026-12-01T00:00:00Z',
  },
  {
    id: 2,
    username: 'alice',
    role: 'user',
    disabled: false,
    avatar_url: null,
    created_at: '2026-12-01T00:01:00Z',
  },
]

function renderPage() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <UsersPage />
    </QueryClientProvider>,
  )
}

describe('UsersPage', () => {
  it('lists users, creates an account, toggles status and resets a password', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, _init?: RequestInit) => {
      const url = String(input)
      if (url === '/api/admin/users') return jsonResponse({ users: USERS })
      if (url === '/api/admin/users/2/reset-password') return jsonResponse({ user: { id: 2 } })
      if (url === '/api/admin/users/2') return jsonResponse({ user: { id: 2, disabled: true } })
      if (url.startsWith('/api/admin/users')) {
        return jsonResponse({ user: { id: 3, username: 'bob', role: 'user' } }, 201)
      }
      return new Response('not found', { status: 404 })
    })
    vi.stubGlobal('fetch', fetchMock)
    vi.stubGlobal('confirm', vi.fn(() => true))
    vi.stubGlobal('prompt', vi.fn(() => 'reset-password-123'))

    renderPage()

    expect(await screen.findByText('alice')).toBeInTheDocument()
    const aliceCell = screen.getByText('alice').closest('td') as HTMLElement
    expect(within(aliceCell).getByText('A')).toBeInTheDocument()
    const rootCell = screen.getByText('root').closest('td') as HTMLElement
    expect(within(rootCell).getByText('R')).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText('用户名'), { target: { value: 'bob' } })
    fireEvent.change(screen.getByLabelText('初始密码'), { target: { value: 'bob-password-123' } })
    fireEvent.click(screen.getByRole('button', { name: '创建账号' }))
    expect(await screen.findByText('账号已创建')).toBeInTheDocument()
    expect(
      fetchMock.mock.calls.some(
        ([input, init]) =>
          String(input) === '/api/admin/users' && (init as RequestInit | undefined)?.method === 'POST',
      ),
    ).toBe(true)

    fireEvent.click(screen.getAllByRole('button', { name: '禁用' })[1])
    await waitFor(() => {
      expect(fetchMock.mock.calls.some(([input]) => String(input) === '/api/admin/users/2')).toBe(true)
    })

    fireEvent.click(screen.getAllByRole('button', { name: '重置密码' })[1])
    await waitFor(() => {
      expect(fetchMock.mock.calls.some(([input]) => String(input) === '/api/admin/users/2/reset-password')).toBe(true)
    })
  })
})
