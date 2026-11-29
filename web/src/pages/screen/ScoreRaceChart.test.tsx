import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import type { ScorePoint, ScoreRow } from '@/lib/types'
import { ScoreRaceChart, buildSeries } from './ScoreRaceChart'

const scores: ScoreRow[] = [
  { team_id: 1, team_name: 'Red', live_attack: 0, live_total: 300, rank: 1 },
  { team_id: 2, team_name: 'Blue', live_attack: 0, live_total: 200, rank: 2 },
]

const history: ScorePoint[] = [
  { round_seq: 1, team_id: 1, cumulative_total: 100 },
  { round_seq: 2, team_id: 1, cumulative_total: 300 },
  { round_seq: 1, team_id: 2, cumulative_total: 200 },
  { round_seq: 2, team_id: 2, cumulative_total: 150 },
]

afterEach(() => {
  cleanup()
})

describe('ScoreRaceChart', () => {
  it('draws one polyline per team', () => {
    render(<ScoreRaceChart history={history} scores={scores} />)

    expect(screen.getByTestId('series-1').tagName).toBe('polyline')
    expect(screen.getByTestId('series-2').tagName).toBe('polyline')
    expect(screen.getAllByTestId(/^series-/)).toHaveLength(2)
    expect(screen.getByText('Red')).toBeInTheDocument()
    expect(screen.getByText('Blue')).toBeInTheDocument()
  })

  it('waits for the first settled round when history is empty', () => {
    render(<ScoreRaceChart history={[]} scores={scores} />)

    expect(screen.getByText('等待第一回合结算')).toBeInTheDocument()
    expect(screen.queryByRole('img')).not.toBeInTheDocument()
  })

  it('sorts each series by round_seq', () => {
    const shuffled: ScorePoint[] = [
      { round_seq: 3, team_id: 1, cumulative_total: 300 },
      { round_seq: 1, team_id: 1, cumulative_total: 100 },
      { round_seq: 2, team_id: 1, cumulative_total: 200 },
    ]

    const series = buildSeries(shuffled, scores)

    expect(series).toHaveLength(1)
    expect(series[0]!.points.map((point) => point.x)).toEqual([1, 2, 3])
    expect(series[0]!.name).toBe('Red')
  })

  it('falls back to a team id when the score row is unknown', () => {
    const series = buildSeries([{ round_seq: 1, team_id: 9, cumulative_total: 10 }], scores)

    expect(series[0]!.name).toBe('#9')
  })
})
