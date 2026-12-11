import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Target } from '@/lib/types'
import { TargetsPanel } from './TargetsPanel'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

function sampleTarget(overrides: Partial<Target> = {}): Target {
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

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

type Handler = (url: string, init?: RequestInit) => Response | undefined

function stubFetch(handler: Handler) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    return handler(String(input), init) ?? new Response('not found', { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  return fetchMock
}

function renderPanel({ editable = true }: { editable?: boolean } = {}) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <TargetsPanel eventId={1} editable={editable} />
    </QueryClientProvider>,
  )
}

function calledWith(fetchMock: ReturnType<typeof stubFetch>, url: string, method: string) {
  return fetchMock.mock.calls.find(
    ([input, init]) =>
      String(input) === url && (init?.method ?? 'GET').toUpperCase() === method,
  )
}

describe('TargetsPanel', () => {
  it('lists targets with write controls for a draft event', async () => {
    stubFetch((url) =>
      url === '/api/admin/events/1/targets'
        ? jsonResponse({ targets: [sampleTarget()] })
        : undefined,
    )

    renderPanel()

    expect(await screen.findByText('web')).toBeInTheDocument()
    expect(screen.getByText('nginx:1.27')).toBeInTheDocument()
    expect(screen.getByText('8080')).toBeInTheDocument()
    expect(screen.getByText('脚本')).toBeInTheDocument()
    expect(screen.getByText('web/check.sh')).toBeInTheDocument()
    expect(screen.getByText('0.5 CPU · 256 MB · 128 PIDs')).toBeInTheDocument()
    expect(screen.getByText('攻击 50')).toBeInTheDocument()
    expect(screen.getByText('防守 30')).toBeInTheDocument()
    expect(screen.getByText('启用', { selector: 'span' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '添加靶机' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '编辑' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '删除' })).toBeInTheDocument()
  })

  it('stays read-only when the event is not a draft', async () => {
    stubFetch((url) =>
      url === '/api/admin/events/1/targets'
        ? jsonResponse({ targets: [sampleTarget()] })
        : undefined,
    )

    renderPanel({ editable: false })

    expect(await screen.findByText('web')).toBeInTheDocument()
    expect(screen.getByText(/只有草稿状态的赛事可以修改靶机/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '添加靶机' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '编辑' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '删除' })).not.toBeInTheDocument()
  })

  it('creates a target with parsed JSON objects and refreshes the list', async () => {
    const fetchMock = stubFetch((url, init) => {
      if (url === '/api/admin/events/1/targets' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse({ targets: [] })
      }
      if (url === '/api/admin/events/1/targets' && init?.method === 'POST') {
        return jsonResponse(sampleTarget({ id: 8, name: 'db' }), 201)
      }
      return undefined
    })

    renderPanel()

    fireEvent.click(await screen.findByRole('button', { name: '添加靶机' }))
    fireEvent.change(screen.getByLabelText('靶机名称'), { target: { value: 'db' } })
    fireEvent.change(screen.getByLabelText('Checker 脚本路径'), {
      target: { value: 'db/check.sh' },
    })
    fireEvent.click(screen.getByRole('button', { name: '添加靶机' }))

    await waitFor(() =>
      expect(calledWith(fetchMock, '/api/admin/events/1/targets', 'POST')).toBeTruthy(),
    )

    const call = calledWith(fetchMock, '/api/admin/events/1/targets', 'POST')
    expect(JSON.parse(String(call?.[1]?.body))).toEqual({
      name: 'db',
      image: 'ubuntu:24.04',
      internal_port: 80,
      env: {},
      flag_delivery: 'file',
      flag_file_path: '/flag',
      checker_type: 'script',
      checker_path: 'db/check.sh',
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
    await waitFor(() => expect(screen.queryByLabelText('靶机名称')).not.toBeInTheDocument())
    expect(
      fetchMock.mock.calls.filter(
        ([input, init]) =>
          String(input) === '/api/admin/events/1/targets' &&
          (init?.method ?? 'GET') === 'GET',
      ),
    ).toHaveLength(2)
  })

  it('edits an existing target with PATCH', async () => {
    const fetchMock = stubFetch((url, init) => {
      if (url === '/api/admin/events/1/targets' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse({ targets: [sampleTarget()] })
      }
      if (url === '/api/admin/events/1/targets/7' && init?.method === 'PATCH') {
        return jsonResponse(sampleTarget({ name: 'web2' }))
      }
      return undefined
    })

    renderPanel()

    fireEvent.click(await screen.findByRole('button', { name: '编辑' }))
    expect(screen.getByLabelText('靶机名称')).toHaveValue('web')
    fireEvent.change(screen.getByLabelText('靶机名称'), { target: { value: 'web2' } })
    fireEvent.click(screen.getByRole('button', { name: '保存修改' }))

    await waitFor(() =>
      expect(calledWith(fetchMock, '/api/admin/events/1/targets/7', 'PATCH')).toBeTruthy(),
    )
    const call = calledWith(fetchMock, '/api/admin/events/1/targets/7', 'PATCH')
    expect(JSON.parse(String(call?.[1]?.body))).toMatchObject({
      name: 'web2',
      image: 'nginx:1.27',
      internal_port: 8080,
      env: { APP_ENV: 'prod' },
      checker_path: 'web/check.sh',
      defense_points: 30,
    })
  })

  it('deletes a target only after confirmation', async () => {
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValue(true)
    const fetchMock = stubFetch((url, init) => {
      if (url === '/api/admin/events/1/targets' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse({ targets: [sampleTarget()] })
      }
      if (url === '/api/admin/events/1/targets/7' && init?.method === 'DELETE') {
        return new Response(null, { status: 204 })
      }
      return undefined
    })

    renderPanel()

    fireEvent.click(await screen.findByRole('button', { name: '删除' }))

    expect(confirmSpy).toHaveBeenCalledTimes(1)
    await waitFor(() =>
      expect(calledWith(fetchMock, '/api/admin/events/1/targets/7', 'DELETE')).toBeTruthy(),
    )
  })

  it('shows backend field errors with Chinese labels', async () => {
    stubFetch((url, init) => {
      if (url === '/api/admin/events/1/targets' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse({ targets: [] })
      }
      if (url === '/api/admin/events/1/targets' && init?.method === 'POST') {
        return jsonResponse(
          {
            error: { code: 'invalid_target', message: '靶机参数不合法' },
            fields: [{ field: 'image', message: '镜像不能为空' }],
          },
          400,
        )
      }
      return undefined
    })

    renderPanel()

    fireEvent.click(await screen.findByRole('button', { name: '添加靶机' }))
    fireEvent.change(screen.getByLabelText('靶机名称'), { target: { value: 'db' } })
    fireEvent.change(screen.getByLabelText('Checker 脚本路径'), {
      target: { value: 'db/check.sh' },
    })
    fireEvent.click(screen.getByRole('button', { name: '添加靶机' }))

    expect(await screen.findByText('靶机参数不合法')).toBeInTheDocument()
    expect(screen.getByText('镜像：镜像不能为空')).toBeInTheDocument()
  })

  it('closes the editor when the panel turns read-only', async () => {
    stubFetch((url) =>
      url === '/api/admin/events/1/targets'
        ? jsonResponse({ targets: [sampleTarget()] })
        : undefined,
    )
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    })
    const { rerender } = render(
      <QueryClientProvider client={queryClient}>
        <TargetsPanel eventId={1} editable />
      </QueryClientProvider>,
    )

    fireEvent.click(await screen.findByRole('button', { name: '编辑' }))
    expect(screen.getByLabelText('靶机名称')).toHaveValue('web')

    rerender(
      <QueryClientProvider client={queryClient}>
        <TargetsPanel eventId={1} editable={false} />
      </QueryClientProvider>,
    )

    expect(screen.queryByLabelText('靶机名称')).not.toBeInTheDocument()
    expect(screen.getByText(/只有草稿状态的赛事可以修改靶机/)).toBeInTheDocument()
  })
})
