import { cleanup, render, screen, fireEvent } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { InstanceMatrix } from './InstanceMatrix'
import type { GameboxView } from '@/lib/types'

function box(overrides: Partial<GameboxView>): GameboxView {
  return {
    id: 1, event_id: 7, team_id: 1, team_name: 'Blue', target_id: 10, target_name: 'shop',
    internal_port: 80, status: 'running', created_at: '', updated_at: '',
    ...overrides,
  }
}

describe('InstanceMatrix', () => {
  beforeEach(cleanup)

  it('renders team × target cells with check state and resets a box', () => {
    const onReset = vi.fn()
    render(
      <InstanceMatrix
        boxes={[box({ id: 9 }), box({ id: 10, team_id: 2, team_name: 'Red', status: 'error' })]}
        checks={{ 9: { gamebox_id: 9, status: 'ok', checked_at: '' } }}
        canReset
        pendingId={null}
        onReset={onReset}
      />,
    )
    expect(screen.getByTestId('cell-1-10').getAttribute('title')).toContain('ok')
    fireEvent.click(screen.getByRole('button', { name: '重置 Blue shop' }))
    expect(onReset).toHaveBeenCalledWith(9)
  })

  it('hides reset when canReset is false', () => {
    render(
      <InstanceMatrix
        boxes={[box({ id: 9 })]}
        checks={{}}
        canReset={false}
        pendingId={null}
        onReset={() => {}}
      />,
    )
    expect(screen.queryByRole('button', { name: '重置 Blue shop' })).not.toBeInTheDocument()
  })
})
