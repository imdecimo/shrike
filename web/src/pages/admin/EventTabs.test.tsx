import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import type { Event } from '@/lib/types'
import { EventTabs } from './EventTabs'

afterEach(cleanup)

function sampleEvent(overrides: Partial<Event> = {}): Event {
  return {
    id: 1,
    name: '春季联赛',
    description: '校内练习赛',
    status: 'draft',
    registration_mode: 'invite',
    start_at: '2026-12-01T02:00:00Z',
    end_at: '2026-12-01T10:00:00Z',
    round_duration_seconds: 300,
    rules: {
      attack_points: 50,
      defense_points: 30,
      down_penalty: 0,
      attack_mode: 'fixed',
      checker_retries: 2,
      checker_grace_seconds: 30,
      show_own_flag: true,
      self_reset: 'off',
      max_team_size: 4,
      teardown_delay_seconds: 600,
    },
    flag_format: 'flag',
    public_scoreboard: true,
    screen_token: 'token',
    created_by: 1,
    created_at: '2026-11-01T00:00:00Z',
    updated_at: '2026-11-01T00:00:00Z',
    ...overrides,
  }
}

describe('EventTabs', () => {
  it('shows overview details and placeholder panels for every tab', () => {
    render(<EventTabs event={sampleEvent()} auditPanel={<p>审计面板</p>} />)

    expect(screen.getByText('校内练习赛')).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: '概览' })).toHaveAttribute('aria-selected', 'true')

    fireEvent.click(screen.getByRole('tab', { name: '靶机' }))
    expect(screen.getByText('暂无靶机')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('tab', { name: '队伍' }))
    expect(screen.getByText('暂无队伍')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('tab', { name: 'Staff' }))
    expect(screen.getByText('暂无 Staff')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('tab', { name: '审计' }))
    expect(screen.getByText('审计面板')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('tab', { name: '概览' }))
    expect(screen.getByText('校内练习赛')).toBeInTheDocument()
  })

  it('resets to the overview tab when the event changes', () => {
    const { rerender } = render(<EventTabs event={sampleEvent()} />)

    fireEvent.click(screen.getByRole('tab', { name: '靶机' }))
    expect(screen.getByText('暂无靶机')).toBeInTheDocument()

    rerender(<EventTabs event={sampleEvent({ id: 2, description: '另一场赛事' })} />)

    expect(screen.getByRole('tab', { name: '概览' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByText('另一场赛事')).toBeInTheDocument()
    expect(screen.queryByText('暂无靶机')).not.toBeInTheDocument()
  })
})
