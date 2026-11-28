import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { PreflightReport } from './PreflightReport'

afterEach(cleanup)

describe('PreflightReport', () => {
  it('marks failed checks red and warnings amber', () => {
    render(
      <PreflightReport
        report={{
          ok: false,
          checks: [
            { name: 'targets', ok: false, message: '至少需要一个启用的靶机' },
            {
              name: 'target:web:flag_delivery',
              ok: true,
              warning: true,
              message: '未交付 Flag（不推荐）',
            },
            { name: 'event', ok: true, message: '春季联赛' },
          ],
        }}
      />,
    )

    expect(screen.getByText('预检未通过')).toBeInTheDocument()
    expect(screen.getByText('至少需要一个启用的靶机')).toHaveClass('text-red-400')
    expect(screen.getByText('未交付 Flag（不推荐）')).toHaveClass('text-amber-300')
    expect(screen.getByText('警告')).toHaveClass('text-amber-300')
    expect(screen.getByText('春季联赛')).toHaveClass('text-emerald-300')
  })

  it('summarises an all-clear report', () => {
    render(
      <PreflightReport
        report={{ ok: true, checks: [{ name: 'event', ok: true, message: '春季联赛' }] }}
      />,
    )

    expect(screen.getByText('全部通过')).toBeInTheDocument()
    expect(screen.queryByText('预检未通过')).not.toBeInTheDocument()
  })

  it('renders a failed summary with the number of failing checks', () => {
    render(
      <PreflightReport
        report={{
          ok: false,
          checks: [
            { name: 'targets', ok: false, message: '至少需要一个启用的靶机' },
            { name: 'teams', ok: false, message: '至少需要一支已批准队伍' },
            { name: 'event', ok: true, message: '春季联赛' },
          ],
        }}
      />,
    )

    expect(screen.getByText('2 项检查未通过')).toBeInTheDocument()
  })

  it('renders an empty state when there are no checks', () => {
    render(<PreflightReport report={{ ok: true, checks: [] }} />)

    expect(screen.getByText('暂无预检项。')).toBeInTheDocument()
    expect(screen.queryByText('全部通过')).not.toBeInTheDocument()
  })

  it('renders nothing without a report', () => {
    const { container } = render(<PreflightReport />)

    expect(container).toBeEmptyDOMElement()
  })
})
