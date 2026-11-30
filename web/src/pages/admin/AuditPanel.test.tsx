import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { consoleApi } from '@/lib/console'
import type { AuditEntry } from '@/lib/types'
import { AuditPanel } from './AuditPanel'

vi.mock('@/lib/console', () => ({ consoleApi: { audit: vi.fn() } }))

function entry(overrides: Partial<AuditEntry> & { id: number }): AuditEntry {
  return {
    actor_user_id: null,
    actor_username: '',
    event_id: 7,
    action: 'a',
    target_type: '',
    target_id: '',
    detail: {},
    ip: '',
    created_at: '',
    ...overrides,
  }
}

function renderPanel() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <AuditPanel eventId={7} />
    </QueryClientProvider>,
  )
}

function rowTexts(): string[] {
  return screen
    .getAllByRole('row')
    .slice(1)
    .map((row) => within(row).getAllByRole('cell')[2].textContent ?? '')
}

describe('AuditPanel', () => {
  beforeEach(() => {
    vi.mocked(consoleApi.audit).mockReset()
  })

  afterEach(cleanup)

  it('renders entries and filters by exact action', async () => {
    vi.mocked(consoleApi.audit).mockResolvedValue({
      entries: [
        entry({
          id: 2, actor_user_id: 1, actor_username: 'boss',
          action: 'score.adjusted', target_type: 'event', target_id: '7',
          detail: { points: 5 }, ip: '10.0.0.1', created_at: '2026-11-30T10:00:00Z',
        }),
      ],
      next_before_id: null,
    })
    renderPanel()
    expect(await screen.findByText('score.adjusted')).toBeInTheDocument()
    expect(screen.getByText('boss')).toBeInTheDocument()
    expect(
      screen.getByText(
        new Date('2026-11-30T10:00:00Z').toLocaleString('zh-CN', {
          dateStyle: 'medium',
          timeStyle: 'medium',
        }),
      ),
    ).toBeInTheDocument()
    expect(screen.getByText('精确匹配动作名')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('动作过滤'), {
      target: { value: 'score.adjusted' },
    })
    fireEvent.click(screen.getByRole('button', { name: '查询' }))
    await waitFor(() =>
      expect(consoleApi.audit).toHaveBeenLastCalledWith(7, {
        action: 'score.adjusted', beforeId: 0, limit: 50,
      }),
    )
  })

  it('refetches when 查询 is pressed twice with the same draft', async () => {
    vi.mocked(consoleApi.audit).mockResolvedValue({
      entries: [entry({ id: 4, action: 'score.adjusted' })],
      next_before_id: null,
    })
    renderPanel()
    await waitFor(() => expect(consoleApi.audit).toHaveBeenCalledTimes(1))
    fireEvent.change(screen.getByLabelText('动作过滤'), {
      target: { value: 'score.adjusted' },
    })
    const query = screen.getByRole('button', { name: '查询' })
    fireEvent.click(query)
    await waitFor(() => expect(consoleApi.audit).toHaveBeenCalledTimes(2))
    // 草稿没改，第二次点击仍然必须重新拉取（并回到第一页）。
    fireEvent.click(query)
    await waitFor(() => expect(consoleApi.audit).toHaveBeenCalledTimes(3))
    expect(consoleApi.audit).toHaveBeenLastCalledWith(7, {
      action: 'score.adjusted', beforeId: 0, limit: 50,
    })
  })

  it('appends the next page below the first, newest first', async () => {
    vi.mocked(consoleApi.audit)
      .mockResolvedValueOnce({
        entries: [
          entry({ id: 10, action: 'page.one.newer' }),
          entry({ id: 9, action: 'page.one.older' }),
        ],
        next_before_id: 9,
      })
      .mockResolvedValueOnce({
        entries: [
          entry({ id: 8, action: 'page.two.newer' }),
          entry({ id: 7, actor_username: 'ghost', action: 'page.two.older', detail: null }),
        ],
        next_before_id: null,
      })
    renderPanel()
    await waitFor(() => expect(rowTexts()).toEqual(['page.one.newer', 'page.one.older']))
    fireEvent.click(screen.getByRole('button', { name: '加载更多' }))
    await waitFor(() =>
      expect(rowTexts()).toEqual([
        'page.one.newer',
        'page.one.older',
        'page.two.newer',
        'page.two.older',
      ]),
    )
    expect(consoleApi.audit).toHaveBeenLastCalledWith(7, { action: '', beforeId: 9, limit: 50 })
    expect(screen.queryByRole('button', { name: '加载更多' })).not.toBeInTheDocument()

    const nullDetailRow = screen.getByText('ghost').closest('tr')
    expect(nullDetailRow).not.toBeNull()
    const detailCell = within(nullDetailRow as HTMLElement).getAllByRole('cell')[5]
    expect(detailCell).toHaveTextContent('—')
    expect(detailCell).not.toHaveAttribute('title')
  })

  it('retries the failed page without promising a missing action', async () => {
    vi.mocked(consoleApi.audit)
      .mockRejectedValueOnce(new Error('boom'))
      .mockResolvedValue({ entries: [entry({ id: 3, action: 'score.adjusted' })], next_before_id: null })
    renderPanel()
    expect(await screen.findByText('审计加载失败，请重试。')).toBeInTheDocument()
    expect(screen.queryByText('没有匹配的审计记录。')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '重试' }))
    expect(await screen.findByText('score.adjusted')).toBeInTheDocument()
    expect(consoleApi.audit).toHaveBeenCalledTimes(2)
  })
})
