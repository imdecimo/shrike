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
    const cell = screen.getByTestId('cell-1-10')
    expect(cell.getAttribute('title')).toContain('正常')
    expect(cell.getAttribute('aria-label')).toContain('Blue')
    expect(cell.getAttribute('aria-label')).toContain('shop')
    expect(cell.getAttribute('aria-label')).toContain('正常')
    fireEvent.click(screen.getByRole('button', { name: '重置 Blue shop' }))
    expect(onReset).toHaveBeenCalledWith(9)
  })

  it('labels a failing check in Chinese and marks unchecked cells', () => {
    render(
      <InstanceMatrix
        boxes={[box({ id: 9 }), box({ id: 10, team_id: 2, team_name: 'Red' })]}
        checks={{ 9: { gamebox_id: 9, status: 'down', checked_at: '' } }}
        canReset={false}
        pendingId={null}
        onReset={() => {}}
      />,
    )
    expect(screen.getByTestId('cell-1-10').getAttribute('title')).toContain('宕机')
    expect(screen.getByTestId('cell-2-10').getAttribute('aria-label')).toContain('未检查')
  })

  it('suppresses the empty state when the caller has a fetch failure', () => {
    const { rerender } = render(
      <InstanceMatrix
        boxes={[]}
        checks={{}}
        canReset={false}
        pendingId={null}
        onReset={() => {}}
      />,
    )
    expect(screen.getByText('还没有实例。')).toBeInTheDocument()
    rerender(
      <InstanceMatrix
        boxes={[]}
        checks={{}}
        emptyMessage={null}
        canReset={false}
        pendingId={null}
        onReset={() => {}}
      />,
    )
    expect(screen.queryByText('还没有实例。')).not.toBeInTheDocument()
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

  it('shows each box SSH command and password, and a dash for teams without credentials', () => {
    render(
      <InstanceMatrix
        boxes={[
          box({ id: 9, ssh: { host: '10.0.0.5', port: 2222, username: 'root', password: 's3cret' } }),
          box({ id: 10, team_id: 2, team_name: 'Red' }),
        ]}
        checks={{}}
        canReset={false}
        pendingId={null}
        onReset={() => {}}
      />,
    )
    expect(screen.getByText('shop root@10.0.0.5:2222')).toBeInTheDocument()
    expect(screen.getByText('密码 s3cret')).toBeInTheDocument()
    expect(screen.getByText('—')).toBeInTheDocument()
  })

  it('copies each SSH command and password', () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true,
    })
    render(
      <InstanceMatrix
        boxes={[box({ id: 9, ssh: { host: '10.0.0.5', port: 2222, username: 'root', password: 's3cret' } })]}
        checks={{}}
        canReset={false}
        pendingId={null}
        onReset={() => {}}
      />,
    )
    fireEvent.click(screen.getByRole('button', { name: '复制 shop SSH 命令' }))
    fireEvent.click(screen.getByRole('button', { name: '复制 shop SSH 密码' }))
    expect(writeText).toHaveBeenCalledWith('ssh root@10.0.0.5 -p 2222')
    expect(writeText).toHaveBeenCalledWith('s3cret')
  })

  it('labels SSH entries with their target when a team runs several boxes', () => {
    render(
      <InstanceMatrix
        boxes={[
          box({ id: 9, ssh: { host: '10.0.0.5', port: 2222, username: 'root', password: 'one' } }),
          box({ id: 10, target_id: 11, target_name: 'blog', ssh: { host: '10.0.0.5', port: 2223, username: 'admin', password: 'two' } }),
        ]}
        checks={{}}
        canReset={false}
        pendingId={null}
        onReset={() => {}}
      />,
    )
    expect(screen.getByText('shop root@10.0.0.5:2222')).toBeInTheDocument()
    expect(screen.getByText('blog admin@10.0.0.5:2223')).toBeInTheDocument()
    expect(screen.getByText('密码 one')).toBeInTheDocument()
    expect(screen.getByText('密码 two')).toBeInTheDocument()
  })
})
