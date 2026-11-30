import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { PasswordPage } from './PasswordPage'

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

function renderPage() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <PasswordPage />
    </QueryClientProvider>,
  )
}

describe('PasswordPage', () => {
  it('submits current and new passwords', async () => {
    const fetchMock = vi.fn(async (_input: RequestInfo | URL) => jsonResponse({ status: 'ok' }))
    vi.stubGlobal('fetch', fetchMock)

    renderPage()
    fireEvent.change(screen.getByLabelText('当前密码'), { target: { value: 'old-password-123' } })
    fireEvent.change(screen.getByLabelText('新密码'), { target: { value: 'new-password-456' } })
    fireEvent.change(screen.getByLabelText('确认新密码'), { target: { value: 'new-password-456' } })
    fireEvent.click(screen.getByRole('button', { name: '修改密码' }))

    expect(await screen.findByText('密码已修改，其他设备上的会话已退出。')).toBeInTheDocument()
    const call = fetchMock.mock.calls[0]
    expect(String(call[0])).toBe('/api/auth/password')
  })

  it('rejects a mismatched confirmation locally', async () => {
    const fetchMock = vi.fn(async (_input: RequestInfo | URL) => jsonResponse({ status: 'ok' }))
    vi.stubGlobal('fetch', fetchMock)

    renderPage()
    fireEvent.change(screen.getByLabelText('当前密码'), { target: { value: 'old-password-123' } })
    fireEvent.change(screen.getByLabelText('新密码'), { target: { value: 'new-password-456' } })
    fireEvent.change(screen.getByLabelText('确认新密码'), { target: { value: 'different-password' } })
    fireEvent.click(screen.getByRole('button', { name: '修改密码' }))

    expect(await screen.findByText('两次输入的新密码不一致')).toBeInTheDocument()
    expect(fetchMock).not.toHaveBeenCalled()
  })
})
