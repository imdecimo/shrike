import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Event, EventRules } from '@/lib/types'
import { EventForm } from './EventForm'

afterEach(cleanup)

function isoLocal(value: string) {
  return new Date(value).toISOString()
}

function localInput(iso: string) {
  const date = new Date(iso)
  const pad = (value: number) => String(value).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
}

function completeEvent(overrides: Partial<Event> = {}): Event {
  return {
    id: 1,
    name: '春季联赛',
    description: '校内练习赛',
    status: 'draft',
    registration_mode: 'invite',
    start_at: '2026-12-01T02:00:00Z',
    end_at: '2026-12-01T10:00:00Z',
    round_duration_seconds: 240,
    rules: {
      attack_points: 80,
      defense_points: 40,
      down_penalty: 0,
      attack_mode: 'fixed',
      checker_retries: 2,
      checker_grace_seconds: 30,
      show_own_flag: true,
      self_reset: 'off',
      max_team_size: 6,
      teardown_delay_seconds: 600,
    },
    flag_format: 'flag',
    public_scoreboard: false,
    screen_token: 'token',
    created_by: 1,
    created_at: '2026-11-01T00:00:00Z',
    updated_at: '2026-11-01T00:00:00Z',
    ...overrides,
  }
}

function fillNameInput(value: string) {
  fireEvent.change(screen.getByLabelText('赛事名称'), { target: { value } })
}

describe('EventForm', () => {
  it('rejects an empty name with a Chinese error and does not submit', async () => {
    const onSubmit = vi.fn()
    render(<EventForm onSubmit={onSubmit} />)

    fireEvent.click(screen.getByRole('button', { name: '创建赛事' }))

    expect(await screen.findByText('赛事名称不能为空')).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('rejects an end time earlier than the start time', async () => {
    const onSubmit = vi.fn()
    render(<EventForm onSubmit={onSubmit} />)

    fillNameInput('秋季赛')
    fireEvent.change(screen.getByLabelText('开始时间'), {
      target: { value: '2026-12-01T18:00' },
    })
    fireEvent.change(screen.getByLabelText('结束时间'), {
      target: { value: '2026-12-01T10:00' },
    })
    fireEvent.click(screen.getByRole('button', { name: '创建赛事' }))

    expect(await screen.findByText('结束时间必须晚于开始时间')).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it.each([
    ['回合时长（秒）', '300.5'],
    ['攻击分值', '10.5'],
    ['防守分值', '10.5'],
    ['队伍人数上限', '2.5'],
  ])('rejects a decimal %s', async (label, value) => {
    const onSubmit = vi.fn()
    render(<EventForm onSubmit={onSubmit} />)

    fillNameInput('小数赛')
    fireEvent.change(screen.getByLabelText(label), { target: { value } })
    fireEvent.click(screen.getByRole('button', { name: '创建赛事' }))

    expect(await screen.findByText('请输入整数')).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('submits the backend payload once with ISO times and full rules', async () => {
    const onSubmit = vi.fn()
    render(<EventForm onSubmit={onSubmit} />)

    fillNameInput('秋季赛')
    fireEvent.change(screen.getByLabelText('赛事描述'), { target: { value: '秋季校内赛' } })
    fireEvent.change(screen.getByLabelText('报名模式'), { target: { value: 'open_approval' } })
    fireEvent.change(screen.getByLabelText('开始时间'), {
      target: { value: '2026-12-01T10:00' },
    })
    fireEvent.change(screen.getByLabelText('结束时间'), {
      target: { value: '2026-12-01T18:00' },
    })
    fireEvent.click(screen.getByRole('button', { name: '创建赛事' }))

    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
    expect(onSubmit).toHaveBeenCalledWith({
      name: '秋季赛',
      description: '秋季校内赛',
      registration_mode: 'open_approval',
      start_at: isoLocal('2026-12-01T10:00'),
      end_at: isoLocal('2026-12-01T18:00'),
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
    })
  })

  it('sends empty strings when the schedule is left blank', async () => {
    const onSubmit = vi.fn()
    render(<EventForm onSubmit={onSubmit} />)

    fillNameInput('无档期赛')
    fireEvent.click(screen.getByRole('button', { name: '创建赛事' }))

    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
    expect(onSubmit.mock.calls[0][0]).toMatchObject({ start_at: '', end_at: '' })
  })

  it('prefills edit mode and falls back to default rules per field', async () => {
    const onSubmit = vi.fn()
    const initial = completeEvent({
      rules: { attack_points: 80, max_team_size: 6 } as EventRules,
    })

    render(<EventForm initial={initial} onSubmit={onSubmit} />)

    expect(screen.getByLabelText('赛事名称')).toHaveValue('春季联赛')
    expect(screen.getByLabelText('赛事描述')).toHaveValue('校内练习赛')
    expect(screen.getByLabelText('报名模式')).toHaveValue('invite')
    expect(screen.getByLabelText('回合时长（秒）')).toHaveValue(240)
    expect(screen.getByLabelText('攻击分值')).toHaveValue(80)
    expect(screen.getByLabelText('防守分值')).toHaveValue(30)
    expect(screen.getByLabelText('队伍人数上限')).toHaveValue(6)
    expect(screen.getByLabelText('公开排行榜')).not.toBeChecked()
    const startInput = screen.getByLabelText('开始时间') as HTMLInputElement
    expect(new Date(startInput.value).toISOString()).toBe(isoLocal(initial.start_at as string))

    fireEvent.click(screen.getByRole('button', { name: '保存修改' }))

    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
    expect(onSubmit.mock.calls[0][0]).toMatchObject({
      name: '春季联赛',
      description: '校内练习赛',
      registration_mode: 'invite',
      start_at: isoLocal(initial.start_at as string),
      end_at: isoLocal(initial.end_at as string),
      round_duration_seconds: 240,
      flag_format: 'flag',
      public_scoreboard: false,
      rules: {
        attack_points: 80,
        defense_points: 30,
        down_penalty: 0,
        attack_mode: 'fixed',
        checker_retries: 2,
        checker_grace_seconds: 30,
        show_own_flag: true,
        self_reset: 'off',
        max_team_size: 6,
        teardown_delay_seconds: 600,
      },
    })
  })

  it('round-trips stored times with seconds in edit mode', async () => {
    const onSubmit = vi.fn()
    const initial = completeEvent({
      start_at: '2026-12-01T09:59:59Z',
      end_at: '2026-12-01T18:30:45Z',
    })

    render(<EventForm initial={initial} onSubmit={onSubmit} />)

    expect(screen.getByLabelText('开始时间')).toHaveValue(localInput(initial.start_at as string))
    expect(screen.getByLabelText('结束时间')).toHaveValue(localInput(initial.end_at as string))

    fireEvent.click(screen.getByRole('button', { name: '保存修改' }))

    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
    expect(onSubmit.mock.calls[0][0]).toMatchObject({
      start_at: isoLocal(initial.start_at as string),
      end_at: isoLocal(initial.end_at as string),
    })
  })
})
