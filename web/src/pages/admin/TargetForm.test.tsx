import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Target } from '@/lib/types'
import { TargetForm } from './TargetForm'

afterEach(cleanup)

function fillBaseFields() {
  fireEvent.change(screen.getByLabelText('靶机名称'), { target: { value: 'web' } })
  fireEvent.change(screen.getByLabelText('Checker 脚本路径'), {
    target: { value: 'web/check.sh' },
  })
}

function completeTarget(overrides: Partial<Target> = {}): Target {
  return {
    id: 7,
    event_id: 1,
    name: 'web',
    description: '',
    image: 'nginx:1.27',
    internal_port: 8080,
    env: { APP_ENV: 'prod' },
    flag_delivery: 'file',
    flag_file_path: '/flag',
    checker_type: 'script',
    checker_path: 'web/check.sh',
    checker_config: {},
    cpu_limit: 0.5,
    memory_mb: 256,
    pids_limit: 128,
    attack_points: 50,
    defense_points: 30,
    enabled: true,
    order_index: 0,
    ssh_enabled: false,
    ssh_port: null,
    ssh_user: 'root',
    created_at: '2026-11-01T00:00:00Z',
    updated_at: '2026-11-01T00:00:00Z',
    ...overrides,
  }
}

describe('TargetForm', () => {
  it('blocks an invalid env JSON document before submit', async () => {
    const onSubmit = vi.fn()
    render(<TargetForm onSubmit={onSubmit} />)

    fillBaseFields()
    fireEvent.change(screen.getByLabelText('环境变量（JSON）'), {
      target: { value: '{bad' },
    })
    fireEvent.click(screen.getByRole('button', { name: '添加靶机' }))

    expect(await screen.findByText('环境变量必须是合法 JSON')).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('blocks an invalid checker_config JSON document before submit', async () => {
    const onSubmit = vi.fn()
    render(<TargetForm onSubmit={onSubmit} />)

    fillBaseFields()
    fireEvent.change(screen.getByLabelText('Checker 配置（JSON）'), {
      target: { value: '{bad' },
    })
    fireEvent.click(screen.getByRole('button', { name: '添加靶机' }))

    expect(await screen.findByText('Checker 配置必须是合法 JSON')).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('requires an absolute flag path for file delivery', async () => {
    const onSubmit = vi.fn()
    render(<TargetForm onSubmit={onSubmit} />)

    fillBaseFields()
    fireEvent.change(screen.getByLabelText('Flag 文件路径'), {
      target: { value: 'flag' },
    })
    fireEvent.click(screen.getByRole('button', { name: '添加靶机' }))

    expect(await screen.findByText('Flag 文件路径必须是容器内绝对路径')).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('rejects checker delivery with a builtin_http checker', async () => {
    const onSubmit = vi.fn()
    render(<TargetForm onSubmit={onSubmit} />)

    fillBaseFields()
    fireEvent.change(screen.getByLabelText('Flag 投放方式'), { target: { value: 'checker' } })
    fireEvent.change(screen.getByLabelText('Checker 类型'), {
      target: { value: 'builtin_http' },
    })
    fireEvent.click(screen.getByRole('button', { name: '添加靶机' }))

    expect(
      await screen.findByText('Flag 由 Checker 判定时 Checker 必须是脚本'),
    ).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('shows delivery hints for the builtin HTTP checker and checker delivery', () => {
    render(<TargetForm onSubmit={vi.fn()} />)

    expect(screen.getByLabelText('Flag 文件路径')).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText('Checker 类型'), {
      target: { value: 'builtin_http' },
    })

    expect(
      screen.getByText(/URL 必须包含 \{host\} 与 \{port\} 占位符/),
    ).toBeInTheDocument()
    expect(screen.queryByLabelText('Checker 脚本路径')).not.toBeInTheDocument()

    fireEvent.change(screen.getByLabelText('Flag 投放方式'), { target: { value: 'checker' } })

    expect(
      screen.getByText('Flag 由 Checker 判定时，Checker 类型只能是脚本。'),
    ).toBeInTheDocument()
    expect(screen.queryByLabelText('Flag 文件路径')).not.toBeInTheDocument()
  })

  it('clears the flag path when delivery is none', async () => {
    const onSubmit = vi.fn()
    render(<TargetForm onSubmit={onSubmit} />)

    fillBaseFields()
    fireEvent.change(screen.getByLabelText('Flag 投放方式'), { target: { value: 'none' } })
    fireEvent.click(screen.getByRole('button', { name: '添加靶机' }))

    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
    expect(onSubmit.mock.calls[0][0]).toMatchObject({
      flag_delivery: 'none',
      flag_file_path: '',
    })
  })

  it('submits one script target with parsed JSON objects and defaults', async () => {
    const onSubmit = vi.fn()
    render(<TargetForm onSubmit={onSubmit} />)

    fillBaseFields()
    fireEvent.change(screen.getByLabelText('环境变量（JSON）'), {
      target: { value: '{"APP_ENV":"prod"}' },
    })
    fireEvent.click(screen.getByRole('button', { name: '添加靶机' }))

    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
    expect(onSubmit).toHaveBeenCalledWith({
      name: 'web',
      image: 'ubuntu:24.04',
      internal_port: 80,
      env: { APP_ENV: 'prod' },
      flag_delivery: 'file',
      flag_file_path: '/flag',
      checker_type: 'script',
      checker_path: 'web/check.sh',
      checker_config: {},
      cpu_limit: 1,
      memory_mb: 512,
      pids_limit: 256,
      attack_points: 50,
      defense_points: null,
      enabled: true,
      order_index: 0,
      ssh_enabled: false,
      ssh_port: null,
      ssh_user: 'root',
    })
  })

  it('prefills an existing target and keeps nullable defense points', async () => {
    const onSubmit = vi.fn()
    render(
      <TargetForm
        initial={completeTarget({
          defense_points: null,
          ssh_enabled: true,
          ssh_port: 2222,
          ssh_user: 'deploy',
        })}
        onSubmit={onSubmit}
      />,
    )

    expect(screen.getByLabelText('靶机名称')).toHaveValue('web')
    expect(screen.getByLabelText('镜像')).toHaveValue('nginx:1.27')
    expect(screen.getByLabelText('内部端口')).toHaveValue(8080)
    expect(screen.getByLabelText('环境变量（JSON）')).toHaveValue(
      JSON.stringify({ APP_ENV: 'prod' }, null, 2),
    )
    expect(screen.getByLabelText('CPU 限制')).toHaveValue(0.5)
    expect(screen.getByLabelText('防守分（留空继承赛事）')).toHaveValue(null)
    expect(screen.getByLabelText('启用 SSH')).toBeChecked()
    expect(screen.getByLabelText('SSH 用户')).toHaveValue('deploy')
    expect(screen.getByLabelText('SSH 端口')).toHaveValue(2222)

    fireEvent.click(screen.getByRole('button', { name: '保存修改' }))

    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
    expect(onSubmit.mock.calls[0][0]).toMatchObject({
      name: 'web',
      image: 'nginx:1.27',
      internal_port: 8080,
      env: { APP_ENV: 'prod' },
      checker_path: 'web/check.sh',
      cpu_limit: 0.5,
      memory_mb: 256,
      pids_limit: 128,
      attack_points: 50,
      defense_points: null,
      order_index: 0,
      ssh_enabled: true,
      ssh_port: 2222,
      ssh_user: 'deploy',
    })
  })

  it('defaults an enabled SSH port to 22 when the field is empty', async () => {
    const onSubmit = vi.fn()
    render(<TargetForm onSubmit={onSubmit} />)

    fillBaseFields()
    fireEvent.click(screen.getByLabelText('启用 SSH'))
    fireEvent.change(screen.getByLabelText('SSH 端口'), { target: { value: '' } })
    fireEvent.click(screen.getByRole('button', { name: '添加靶机' }))

    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
    expect(onSubmit.mock.calls[0][0]).toMatchObject({
      ssh_enabled: true,
      ssh_port: 22,
      ssh_user: 'root',
    })
  })

  it('clears the SSH port when SSH is disabled', async () => {
    const onSubmit = vi.fn()
    render(<TargetForm onSubmit={onSubmit} />)

    fillBaseFields()
    fireEvent.click(screen.getByLabelText('启用 SSH'))
    fireEvent.change(screen.getByLabelText('SSH 端口'), { target: { value: '2222' } })
    fireEvent.change(screen.getByLabelText('SSH 用户'), { target: { value: 'player' } })
    fireEvent.click(screen.getByLabelText('启用 SSH'))
    fireEvent.click(screen.getByRole('button', { name: '添加靶机' }))

    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
    expect(onSubmit.mock.calls[0][0]).toMatchObject({
      ssh_enabled: false,
      ssh_port: null,
      ssh_user: 'player',
    })
  })

  it('ignores invalid SSH fields while SSH is disabled', async () => {
    const onSubmit = vi.fn()
    render(<TargetForm onSubmit={onSubmit} />)

    fillBaseFields()
    fireEvent.click(screen.getByLabelText('启用 SSH'))
    fireEvent.change(screen.getByLabelText('SSH 用户'), { target: { value: 'bad user:name' } })
    fireEvent.change(screen.getByLabelText('SSH 端口'), { target: { value: '0' } })
    fireEvent.click(screen.getByLabelText('启用 SSH'))
    fireEvent.click(screen.getByRole('button', { name: '添加靶机' }))

    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
    expect(screen.queryByText('SSH 用户需为 1–32 个非空白、非冒号字符')).not.toBeInTheDocument()
    expect(screen.queryByText('SSH 端口需在 1–65535 之间')).not.toBeInTheDocument()
  })

  it('rejects an SSH port equal to the internal port', async () => {
    const onSubmit = vi.fn()
    render(<TargetForm onSubmit={onSubmit} />)

    fillBaseFields()
    fireEvent.click(screen.getByLabelText('启用 SSH'))
    fireEvent.change(screen.getByLabelText('SSH 端口'), { target: { value: '80' } })
    fireEvent.click(screen.getByRole('button', { name: '添加靶机' }))

    expect(await screen.findByText('SSH 端口不能与服务端口相同')).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('rejects an SSH user with whitespace or a colon', async () => {
    const onSubmit = vi.fn()
    render(<TargetForm onSubmit={onSubmit} />)

    fillBaseFields()
    fireEvent.click(screen.getByLabelText('启用 SSH'))
    fireEvent.change(screen.getByLabelText('SSH 用户'), { target: { value: 'bad user' } })
    fireEvent.click(screen.getByRole('button', { name: '添加靶机' }))

    expect(
      await screen.findByText('SSH 用户需为 1–32 个非空白、非冒号字符'),
    ).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()
  })
})
