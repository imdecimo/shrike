import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ProfilePage } from './ProfilePage'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })

function renderPage() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={qc}>
      <ProfilePage />
    </QueryClientProvider>,
  )
}

describe('ProfilePage', () => {
  it('uploads and removes an avatar', async () => {
    let avatar: string | null = null
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      if (url === '/api/auth/me') return json({ user: { id: 1, username: 'alice', role: 'user', avatar_url: avatar }, csrf_token: 'c' })
      if (url === '/api/account/avatar' && init?.method === 'POST') {
        avatar = '/uploads/avatars/a.png'
        return json({ avatar_url: avatar }, 201)
      }
      if (url === '/api/account/avatar' && init?.method === 'DELETE') {
        avatar = null
        return new Response(null, { status: 204 })
      }
      return new Response('not found', { status: 404 })
    })
    vi.stubGlobal('fetch', fetchMock)
    renderPage()

    expect(await screen.findByText('A')).toBeInTheDocument()
    const file = new File([new Uint8Array([1, 2, 3])], 'a.png', { type: 'image/png' })
    fireEvent.change(screen.getByLabelText('选择头像'), { target: { files: [file] } })
    fireEvent.click(screen.getByRole('button', { name: '上传头像' }))
    expect(await screen.findByRole('img', { name: 'alice 的头像' })).toBeInTheDocument()
    const uploadCall = fetchMock.mock.calls.find(([u]) => String(u) === '/api/account/avatar')
    expect(uploadCall).toBeTruthy()
    expect((uploadCall![1] as RequestInit).body).toBeInstanceOf(FormData)

    fireEvent.click(screen.getByRole('button', { name: '移除头像' }))
    await waitFor(() => expect(screen.queryByRole('img', { name: 'alice 的头像' })).toBeNull())
    expect(await screen.findByText('A')).toBeInTheDocument()
  })

  it('shows the ApiError message when the upload is rejected', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input)
      if (url === '/api/auth/me') return json({ user: { id: 1, username: 'alice', role: 'user', avatar_url: null }, csrf_token: 'c' })
      if (url === '/api/account/avatar') {
        return json({ error: { code: 'unsupported_media', message: '只支持 PNG 或 JPEG' } }, 415)
      }
      return new Response('not found', { status: 404 })
    })
    vi.stubGlobal('fetch', fetchMock)
    renderPage()

    expect(await screen.findByText('A')).toBeInTheDocument()
    const file = new File([new Uint8Array([1, 2, 3])], 'a.txt', { type: 'text/plain' })
    fireEvent.change(screen.getByLabelText('选择头像'), { target: { files: [file] } })
    fireEvent.click(screen.getByRole('button', { name: '上传头像' }))

    expect(await screen.findByText('只支持 PNG 或 JPEG')).toBeInTheDocument()
  })
})
