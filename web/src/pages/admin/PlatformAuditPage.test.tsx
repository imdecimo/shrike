import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { PlatformAuditPage } from './PlatformAuditPage'

afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.unstubAllGlobals() })

const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })

it('loads global audit without an event filter', async () => {
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input)
    if (url.startsWith('/api/admin/events')) return json({ events: [] })
    if (url.startsWith('/api/admin/audit')) return json({ entries: [{ id: 1, action: 'auth.login.success', actor_username: 'decimo', detail: null, ip: '', created_at: '2026-12-01T00:00:00Z' }], next_before_id: null })
    return new Response('not found', { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(<QueryClientProvider client={qc}><PlatformAuditPage /></QueryClientProvider>)
  expect(await screen.findByText('auth.login.success')).toBeInTheDocument()
  const auditCall = fetchMock.mock.calls.find(([u]) => String(u).startsWith('/api/admin/audit?'))
  expect(auditCall).toBeTruthy()
  expect(String(auditCall![0])).not.toContain('event_id=')
  expect(fetchMock.mock.calls.some(([u]) => String(u).includes('/api/admin/audit?'))).toBe(true)
})
