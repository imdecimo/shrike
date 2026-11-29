import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { RoundOpsPanel } from './RoundOpsPanel'

const rounds = [
  { id: 1, event_id: 7, seq: 1, status: 'settled', planned_start_at: '', started_at: '', ended_at: '', paused_at: null },
  { id: 2, event_id: 7, seq: 2, status: 'running', planned_start_at: '', started_at: '', ended_at: '', paused_at: null },
] as const
const teams = [
  { id: 1, event_id: 7, name: 'Blue', affiliation: '', invite_code: 'a', status: 'approved', member_count: 2, created_at: '', updated_at: '' },
] as const

describe('RoundOpsPanel', () => {
  beforeEach(cleanup)

  it('pauses a running event', () => {
    const onTransition = vi.fn()
    render(
      <RoundOpsPanel
        eventStatus="running"
        rounds={[...rounds]}
        teams={[...teams]}
        adjustments={[]}
        canOperate
        canFinish
        pending={false}
        onTransition={onTransition}
        onRecompute={() => {}}
        onAdjust={() => {}}
      />,
    )
    fireEvent.click(screen.getByRole('button', { name: '暂停' }))
    expect(onTransition).toHaveBeenCalledWith('pause')
  })

  it('recomputes from the latest settled round when the event is not live', () => {
    const onRecompute = vi.fn()
    render(
      <RoundOpsPanel
        eventStatus="finished"
        rounds={[...rounds]}
        teams={[...teams]}
        adjustments={[]}
        canOperate
        canFinish
        pending={false}
        onTransition={() => {}}
        onRecompute={onRecompute}
        onAdjust={() => {}}
      />,
    )
    fireEvent.click(screen.getByRole('button', { name: /重算/ }))
    expect(onRecompute).toHaveBeenCalledWith(1)
  })

  it('recomputes while the event is paused', () => {
    const onRecompute = vi.fn()
    render(
      <RoundOpsPanel
        eventStatus="paused"
        rounds={[...rounds]}
        teams={[...teams]}
        adjustments={[]}
        canOperate
        canFinish
        pending={false}
        onTransition={() => {}}
        onRecompute={onRecompute}
        onAdjust={() => {}}
      />,
    )
    fireEvent.click(screen.getByRole('button', { name: /重算/ }))
    expect(onRecompute).toHaveBeenCalledWith(1)
  })

  it('hides recompute while a round is still live', () => {
    render(
      <RoundOpsPanel
        eventStatus="running"
        rounds={[...rounds]}
        teams={[...teams]}
        adjustments={[]}
        canOperate
        canFinish
        pending={false}
        onTransition={() => {}}
        onRecompute={() => {}}
        onAdjust={() => {}}
      />,
    )
    expect(screen.queryByRole('button', { name: /重算/ })).toBeNull()
  })

  it('submits an adjustment with the focused round', () => {
    const onAdjust = vi.fn()
    render(
      <RoundOpsPanel
        eventStatus="paused"
        rounds={[...rounds]}
        teams={[...teams]}
        adjustments={[]}
        canOperate
        canFinish
        pending={false}
        onTransition={() => {}}
        onRecompute={() => {}}
        onAdjust={onAdjust}
      />,
    )
    fireEvent.change(screen.getByLabelText('队伍'), { target: { value: '1' } })
    fireEvent.change(screen.getByLabelText('分值'), { target: { value: '-20' } })
    fireEvent.change(screen.getByLabelText('原因'), { target: { value: '迟到' } })
    fireEvent.click(screen.getByRole('button', { name: '记录加减分' }))
    expect(onAdjust).toHaveBeenCalledWith({ team_id: 1, points: -20, reason: '迟到' })
  })

  it('lets referees operate but not finish the event', () => {
    render(
      <RoundOpsPanel
        eventStatus="running"
        rounds={[...rounds]}
        teams={[...teams]}
        adjustments={[]}
        canOperate
        canFinish={false}
        pending={false}
        onTransition={() => {}}
        onRecompute={() => {}}
        onAdjust={() => {}}
      />,
    )
    expect(screen.getByRole('button', { name: '暂停' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '记录加减分' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '结束' })).not.toBeInTheDocument()
  })

  it('disables the adjustment submit while pending', () => {
    render(
      <RoundOpsPanel
        eventStatus="paused"
        rounds={[...rounds]}
        teams={[...teams]}
        adjustments={[]}
        canOperate
        canFinish
        pending
        onTransition={() => {}}
        onRecompute={() => {}}
        onAdjust={() => {}}
      />,
    )
    fireEvent.change(screen.getByLabelText('队伍'), { target: { value: '1' } })
    fireEvent.change(screen.getByLabelText('分值'), { target: { value: '-20' } })
    fireEvent.change(screen.getByLabelText('原因'), { target: { value: '迟到' } })
    expect(screen.getByRole('button', { name: '记录加减分' })).toBeDisabled()
  })

  it('disables the adjustment submit when no round is focused', () => {
    render(
      <RoundOpsPanel
        eventStatus="paused"
        rounds={[]}
        teams={[...teams]}
        adjustments={[]}
        canOperate
        canFinish
        pending={false}
        onTransition={() => {}}
        onRecompute={() => {}}
        onAdjust={() => {}}
      />,
    )
    fireEvent.change(screen.getByLabelText('队伍'), { target: { value: '1' } })
    fireEvent.change(screen.getByLabelText('分值'), { target: { value: '-20' } })
    fireEvent.change(screen.getByLabelText('原因'), { target: { value: '迟到' } })
    expect(screen.getByRole('button', { name: '记录加减分' })).toBeDisabled()
  })

  it('keeps the adjustment form when the submission fails', async () => {
    const onAdjust = vi.fn().mockRejectedValue(new Error('boom'))
    render(
      <RoundOpsPanel
        eventStatus="paused"
        rounds={[...rounds]}
        teams={[...teams]}
        adjustments={[]}
        canOperate
        canFinish
        pending={false}
        onTransition={() => {}}
        onRecompute={() => {}}
        onAdjust={onAdjust}
      />,
    )
    fireEvent.change(screen.getByLabelText('队伍'), { target: { value: '1' } })
    fireEvent.change(screen.getByLabelText('分值'), { target: { value: '-20' } })
    fireEvent.change(screen.getByLabelText('原因'), { target: { value: '迟到' } })
    fireEvent.click(screen.getByRole('button', { name: '记录加减分' }))
    await waitFor(() => expect(screen.getByLabelText('原因')).toHaveValue('迟到'))
    expect(screen.getByLabelText('分值')).toHaveValue(-20)
  })

  it('clears the adjustment form only after the submission resolves', async () => {
    const onAdjust = vi.fn().mockResolvedValue(undefined)
    render(
      <RoundOpsPanel
        eventStatus="paused"
        rounds={[...rounds]}
        teams={[...teams]}
        adjustments={[]}
        canOperate
        canFinish
        pending={false}
        onTransition={() => {}}
        onRecompute={() => {}}
        onAdjust={onAdjust}
      />,
    )
    fireEvent.change(screen.getByLabelText('队伍'), { target: { value: '1' } })
    fireEvent.change(screen.getByLabelText('分值'), { target: { value: '-20' } })
    fireEvent.change(screen.getByLabelText('原因'), { target: { value: '迟到' } })
    fireEvent.click(screen.getByRole('button', { name: '记录加减分' }))
    await waitFor(() => expect(screen.getByLabelText('原因')).toHaveValue(''))
  })
})
