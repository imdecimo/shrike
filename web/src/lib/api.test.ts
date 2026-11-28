import { afterEach, describe, expect, it, vi } from 'vitest'
import { api, setCSRFToken } from './api'

describe('api client', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    setCSRFToken('')
  })

  it('adds the CSRF header on unsafe methods', async () => {
    setCSRFToken('csrf-123')
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    )
    vi.stubGlobal('fetch', fetchMock)

    await api('/submissions', { method: 'POST', body: JSON.stringify({ flag: 'x' }) })

    const init = fetchMock.mock.calls[0][1] as RequestInit
    expect(new Headers(init.headers).get('X-CSRF-Token')).toBe('csrf-123')
    expect(init.credentials).toBe('include')
  })

  it('does not add the CSRF header on GET', async () => {
    setCSRFToken('csrf-123')
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    )
    vi.stubGlobal('fetch', fetchMock)

    await api('/auth/me')
    const init = fetchMock.mock.calls[0][1] as RequestInit
    expect(new Headers(init.headers).get('X-CSRF-Token')).toBeNull()
  })
})
