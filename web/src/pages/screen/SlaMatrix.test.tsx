import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import type { CheckState, GameboxState } from '@/lib/types'
import { SlaMatrix } from './SlaMatrix'

const gameboxes: GameboxState[] = [
  { id: 1, team_id: 10, team_name: 'Red', target_id: 100, target_name: 'shop', status: 'running' },
  { id: 2, team_id: 20, team_name: 'Blue', target_id: 100, target_name: 'shop', status: 'running' },
]

const checks: Record<number, CheckState> = {
  1: { gamebox_id: 1, status: 'ok', checked_at: '2026-11-29T10:00:00Z' },
}

afterEach(() => {
  cleanup()
})

describe('SlaMatrix', () => {
  it('colors an ok check green and leaves unchecked cells grey', () => {
    render(<SlaMatrix gameboxes={gameboxes} checks={checks} />)

    expect(screen.getByTestId('cell-10-100').className).toContain('bg-emerald-500/80')
    expect(screen.getByTestId('cell-20-100').className).toContain('bg-slate-700/70')
  })

  it('shows the check status in the cell title', () => {
    render(<SlaMatrix gameboxes={gameboxes} checks={checks} />)

    expect(screen.getByTestId('cell-10-100')).toHaveAttribute('title', 'Red / shop: ok')
    expect(screen.getByTestId('cell-20-100')).toHaveAttribute('title', 'Blue / shop: running')
  })

  it('colors a down check red', () => {
    render(
      <SlaMatrix
        gameboxes={gameboxes}
        checks={{ 1: { gamebox_id: 1, status: 'down', checked_at: '2026-11-29T10:00:00Z' } }}
      />,
    )

    expect(screen.getByTestId('cell-10-100').className).toContain('bg-red-500/80')
  })

  it('marks an undeployed cell as grey', () => {
    const withSecondTarget: GameboxState[] = [
      gameboxes[0]!,
      { id: 3, team_id: 20, team_name: 'Blue', target_id: 200, target_name: 'api', status: 'running' },
    ]

    render(<SlaMatrix gameboxes={withSecondTarget} checks={checks} />)

    expect(screen.getByTestId('cell-10-200').className).toContain('bg-slate-700/70')
    expect(screen.getByTestId('cell-10-200')).toHaveAttribute('title', '未部署')
  })

  it('shows an empty hint when nothing is deployed', () => {
    render(<SlaMatrix gameboxes={[]} checks={{}} />)

    expect(screen.getByText('暂无靶机')).toBeInTheDocument()
  })
})
