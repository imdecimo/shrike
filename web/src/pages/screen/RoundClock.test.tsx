import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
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
})
