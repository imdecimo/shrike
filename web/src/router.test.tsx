import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider } from '@tanstack/react-router'
import { cleanup, render, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

const event = {
  id: 7, name: 'E2E CTF', description: '', status: 'running', registration_mode: 'open_approval',
  start_at: null, end_at: null, round_duration_seconds: 120, flag_format: 'flag',
  public_scoreboard: true,
  rules: {
    attack_points: 50, defense_points: 30, down_penalty: 0, attack_mode: 'fixed',
    checker_retries: 2, checker_grace_seconds: 30, show_own_flag: true, self_reset: 'off',
    max_team_size: 4, teardown_delay_seconds: 600,
  },
  created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-01T00:00:00Z',
}

const json = (body: unknown) =>
  new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

it('redirects the legacy event detail and live urls', async () => {
  window.history.pushState({}, '', '/admin/events/7')
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input)
    if (url === '/api/auth/me') {
      return json({ user: { id: 1, username: 'root', role: 'platform_admin' }, csrf_token: 't' })
    }
    if (url === '/api/setup/status') return json({ needs_setup: false })
    if (url === '/api/admin/events/7') return json(event)
    if (url === '/api/admin/events/7/staff') return json({ staff: [] })
    return new Response('not found', { status: 404 })
  }))
  const { router } = await import('./router')
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={qc}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
  await waitFor(() => expect(router.state.location.pathname).toBe('/admin/events/7/overview'))
  await router.navigate({ to: '/admin/events/$eventId/live', params: { eventId: '7' } })
  await waitFor(() => expect(router.state.location.pathname).toBe('/admin/events/7/ops'))
})
