import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { consoleApi } from '@/lib/console'
import type { AlertView } from '@/lib/types'
import { AlertsPanel } from './AlertsPanel'

vi.mock('@/lib/console', () => ({ consoleApi: { alerts: vi.fn() } }))

const sharedFlag: AlertView = {
  id: 1,
  event_id: 7,
  rule: 'shared_flag',
  severity: 'warning',
  subject: 'flag:1:2',
  detail: { teams: 3 },
  created_at: '2026-11-30T10:00:00Z',
}

function renderPanel() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <AlertsPanel eventId={7} />
    </QueryClientProvider>,
  )
}

describe('AlertsPanel', () => {
  beforeEach(() => {
    vi.mocked(consoleApi.alerts).mockReset()
  })

  afterEach(cleanup)

  it('renders the rule in Chinese next to its subject', async () => {
    vi.mocked(consoleApi.alerts).mockResolvedValue({ alerts: [sharedFlag] })
    renderPanel()
    expect(await screen.findByText('共享 Flag · flag:1:2')).toBeInTheDocument()
    expect(consoleApi.alerts).toHaveBeenCalledWith(7, 50)
  })

  it('renders the Chinese severity and the localized time', async () => {
    vi.mocked(consoleApi.alerts).mockResolvedValue({ alerts: [sharedFlag] })
    renderPanel()
    expect(await screen.findByText('警告')).toBeInTheDocument()
    expect(
      screen.getByText(
        new Date('2026-11-30T10:00:00Z').toLocaleString('zh-CN', {
          dateStyle: 'medium',
          timeStyle: 'medium',
        }),
      ),
    ).toBeInTheDocument()
  })

  it('shows the failure instead of the empty state', async () => {
    vi.mocked(consoleApi.alerts).mockRejectedValue(new Error('服务器错误'))
    renderPanel()
    expect(await screen.findByText('告警加载失败。')).toBeInTheDocument()
    expect(screen.queryByText('暂无告警。')).not.toBeInTheDocument()
  })

  it('says there are no alerts for an empty list', async () => {
    vi.mocked(consoleApi.alerts).mockResolvedValue({ alerts: [] })
    renderPanel()
    expect(await screen.findByText('暂无告警。')).toBeInTheDocument()
  })
})
