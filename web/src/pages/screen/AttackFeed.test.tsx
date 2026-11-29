import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import type { SubmissionRow } from '@/lib/types'
import { AttackFeed } from './AttackFeed'

function submission(id: number): SubmissionRow {
  return {
    id,
    round_seq: 1,
    submitter_team_id: id,
    submitter_team_name: `attacker-${id}`,
    victim_team_name: `victim-${id}`,
    target_name: 'shop',
    points: id,
    created_at: '2026-11-29T10:00:00Z',
  }
}

afterEach(() => {
  cleanup()
})

describe('AttackFeed', () => {
  it('renders at most ten submissions', () => {
    render(<AttackFeed submissions={Array.from({ length: 12 }, (_, index) => submission(index + 1))} />)

    expect(screen.getAllByRole('listitem')).toHaveLength(10)
  })

  it('keeps the incoming order', () => {
    render(<AttackFeed submissions={[submission(3), submission(1), submission(2)]} />)

    const items = screen.getAllByRole('listitem')
    expect(items[0]).toHaveTextContent('attacker-3')
    expect(items[1]).toHaveTextContent('attacker-1')
    expect(items[2]).toHaveTextContent('attacker-2')
  })

  it('shows attacker, victim, target and points', () => {
    render(<AttackFeed submissions={[submission(9)]} />)

    const item = screen.getByRole('listitem')
    expect(item).toHaveTextContent('attacker-9')
    expect(item).toHaveTextContent('victim-9')
    expect(item).toHaveTextContent('shop')
    expect(item).toHaveTextContent('+9')
  })

  it('shows an empty hint when there are no submissions', () => {
    render(<AttackFeed submissions={[]} />)

    expect(screen.getByText('暂无提交')).toBeInTheDocument()
  })
})
