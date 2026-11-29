import { cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import type { ScoreRow } from '@/lib/types'
import { ScoreBoard } from './ScoreBoard'

const scores: ScoreRow[] = [
  { team_id: 7, team_name: 'lantern', live_attack: 120, live_total: 980, rank: 2 },
  { team_id: 3, team_name: 'atlas', live_attack: 340, live_total: 1520, rank: 1 },
]

afterEach(() => {
  cleanup()
})

describe('ScoreBoard', () => {
  it('renders rows in the order the server sent them', () => {
    render(<ScoreBoard scores={scores} />)

    const rows = screen.getAllByTestId(/^score-row-/)
    expect(rows.map((row) => row.getAttribute('data-testid'))).toEqual([
      'score-row-7',
      'score-row-3',
    ])
  })

  it('shows rank, attack and total', () => {
    render(<ScoreBoard scores={scores} />)

    const first = screen.getByTestId('score-row-7')
    expect(within(first).getByText('lantern')).toBeInTheDocument()
    expect(within(first).getByText('2')).toBeInTheDocument()
    expect(within(first).getByText('+120')).toBeInTheDocument()
    expect(within(first).getByText('980')).toBeInTheDocument()
  })

  it('shows an empty hint when there are no scores', () => {
    render(<ScoreBoard scores={[]} />)

    expect(screen.getByText('暂无分数')).toBeInTheDocument()
  })
})
