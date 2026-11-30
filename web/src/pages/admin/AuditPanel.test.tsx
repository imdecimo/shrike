import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup } from '@testing-library/react'
import { consoleApi } from '@/lib/console'
import { AuditPanel } from './AuditPanel'

vi.mock('@/lib/console', () => ({ consoleApi: { audit: vi.fn() } }))

function renderPanel() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <AuditPanel eventId={7} />
    </QueryClientProvider>,
  )
}

describe('AuditPanel', () => {
  afterEach(cleanup)

  it('renders entries and filters by action', async () => {
    vi.mocked(consoleApi.audit).mockResolvedValue({
      entries: [
        {
          id: 2, actor_user_id: 1, actor_username: 'boss', event_id: 7,
          action: 'score.adjusted', target_type: 'event', target_id: '7',
          detail: { points: 5 }, ip: '10.0.0.1', created_at: '2026-11-30T10:00:00Z',
        },
      ],
      next_before_id: null,
    })
    renderPanel()
    expect(await screen.findByText('score.adjusted')).toBeInTheDocument()
    expect(screen.getByText('boss')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('动作过滤'), { target: { value: 'score.' } })
    fireEvent.click(screen.getByRole('button', { name: '查询' }))
    await waitFor(() =>
      expect(consoleApi.audit).toHaveBeenLastCalledWith(7, { action: 'score.', beforeId: 0, limit: 50 }),
    )
  })

  it('loads the next page with before_id', async () => {
    vi.mocked(consoleApi.audit)
      .mockResolvedValueOnce({
        entries: [{ id: 10, actor_user_id: null, actor_username: '', event_id: 7, action: 'a', target_type: '', target_id: '', detail: {}, ip: '', created_at: '' }],
        next_before_id: 10,
      })
      .mockResolvedValueOnce({ entries: [], next_before_id: null })
    renderPanel()
    fireEvent.click(await screen.findByRole('button', { name: '加载更多' }))
    await waitFor(() =>
      expect(consoleApi.audit).toHaveBeenLastCalledWith(7, { action: '', beforeId: 10, limit: 50 }),
    )
  })
})
