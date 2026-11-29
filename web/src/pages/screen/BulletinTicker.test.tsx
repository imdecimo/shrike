import { act, cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { BulletinRow } from '@/lib/types'
import { BulletinTicker } from './BulletinTicker'

const bulletins: BulletinRow[] = [
  { id: 1, title: '第一回合开始', body: '攻击窗口已开放', severity: 'info', published_at: '2026-11-29T10:00:00Z' },
  { id: 2, title: '服务异常', body: 'Shop 靶机重启中', severity: 'critical', published_at: '2026-11-29T10:01:00Z' },
]

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.useRealTimers()
})

describe('BulletinTicker', () => {
  it('rotates to the next bulletin after the interval', () => {
    vi.useFakeTimers()
    render(<BulletinTicker bulletins={bulletins} intervalMs={8000} />)

    expect(screen.getByText('第一回合开始')).toBeInTheDocument()
    expect(screen.getByText('1/2')).toBeInTheDocument()

    act(() => {
      vi.advanceTimersByTime(8000)
    })

    expect(screen.getByText('服务异常')).toBeInTheDocument()
    expect(screen.getByText('2/2')).toBeInTheDocument()
    expect(screen.getByText('紧急')).toBeInTheDocument()
  })

  it('does not start a timer for a single bulletin', () => {
    const spy = vi.spyOn(window, 'setInterval')
    render(<BulletinTicker bulletins={[bulletins[0]!]} intervalMs={8000} />)

    expect(spy).not.toHaveBeenCalled()
    expect(screen.getByText('第一回合开始')).toBeInTheDocument()
    expect(screen.getByText('1/1')).toBeInTheDocument()
  })

  it('never flashes the empty hint when the list shrinks', async () => {
    vi.useFakeTimers()
    const { rerender } = render(<BulletinTicker bulletins={bulletins} intervalMs={8000} />)

    act(() => {
      vi.advanceTimersByTime(8000)
    })
    expect(screen.getByText('服务异常')).toBeInTheDocument()

    const flashes: string[] = []
    const observer = new MutationObserver((records) => {
      for (const record of records) {
        for (const node of Array.from(record.addedNodes)) {
          if (node.nodeType === Node.ELEMENT_NODE && node.textContent === '暂无公告') {
            flashes.push(node.textContent)
          }
        }
      }
    })
    observer.observe(document.body, { childList: true, subtree: true })

    rerender(<BulletinTicker bulletins={[bulletins[0]!]} intervalMs={8000} />)
    await Promise.resolve()
    observer.disconnect()

    expect(flashes).toEqual([])
    expect(screen.getByText('第一回合开始')).toBeInTheDocument()
    expect(screen.getByText('1/1')).toBeInTheDocument()
  })

  it('shows an empty hint when there are no bulletins', () => {
    render(<BulletinTicker bulletins={[]} />)

    expect(screen.getByText('暂无公告')).toBeInTheDocument()
  })
})
