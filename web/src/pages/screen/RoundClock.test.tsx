import { act, cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { RoundClock, formatClock, roundRemainingMs } from './RoundClock'

const round = {
  id: 1,
  seq: 3,
  status: 'running',
  started_at: '2026-11-29T10:00:00Z',
  ended_at: '2026-11-29T10:05:00Z',
  paused_at: null,
}

afterEach(() => {
  cleanup()
  vi.useRealTimers()
})

describe('RoundClock', () => {
  it('formats minutes and seconds', () => {
    expect(formatClock(61_000)).toBe('01:01')
    expect(formatClock(0)).toBe('00:00')
  })

  it('freezes while paused', () => {
    const paused = { ...round, paused_at: '2026-11-29T10:01:00Z' }
    expect(roundRemainingMs(paused, Date.parse('2026-11-29T10:04:00Z'))).toBe(240_000)
  })

  it('renders the remaining time', () => {
    render(<RoundClock round={round} eventStatus="running" now={Date.parse('2026-11-29T10:04:00Z')} />)
    expect(screen.getByText('01:00')).toBeInTheDocument()
  })

  it('counts down one second per second', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-11-29T10:04:00Z'))
    render(<RoundClock round={round} eventStatus="running" />)
    expect(screen.getByText('01:00')).toBeInTheDocument()

    act(() => {
      vi.advanceTimersByTime(1000)
    })
    expect(screen.getByText('00:59')).toBeInTheDocument()

    act(() => {
      vi.advanceTimersByTime(1000)
    })
    expect(screen.getByText('00:58')).toBeInTheDocument()
  })

  it('re-anchors the baseline when a paused round resumes', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-11-29T10:00:00Z'))
    const { rerender } = render(<RoundClock round={round} eventStatus="running" />)
    expect(screen.getByText('05:00')).toBeInTheDocument()

    act(() => {
      vi.advanceTimersByTime(2000)
    })
    expect(screen.getByText('04:58')).toBeInTheDocument()

    rerender(<RoundClock round={{ ...round, paused_at: '2026-11-29T10:00:02Z' }} eventStatus="paused" />)
    expect(screen.getByText('回合暂停')).toBeInTheDocument()
    expect(screen.getByText('04:58')).toBeInTheDocument()

    vi.setSystemTime(new Date('2026-11-29T10:01:02Z'))
    rerender(<RoundClock round={{ ...round, ended_at: '2026-11-29T10:06:00Z' }} eventStatus="running" />)
    expect(screen.getByText('04:58')).toBeInTheDocument()
    expect(screen.queryByText('00:00')).not.toBeInTheDocument()
  })
})
