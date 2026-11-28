import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { StaffMember } from '@/lib/types'
import { StaffPanel } from './StaffPanel'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

function sampleStaff(overrides: Partial<StaffMember> = {}): StaffMember {
  return { user_id: 9, username: 'root', role: 'admin', ...overrides }
}

function meResponse(role: string) {
  return {
    user: { id: 1, username: 'root', role },
    csrf_token: 'csrf-token',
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

function renderPanel() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <StaffPanel eventId={1} />
    </QueryClientProvider>,
  )
}

function calledWith(fetchMock: ReturnType<typeof stubFetch>, url: string, method: string) {
  return fetchMock.mock.calls.find(
    ([input, init]) => String(input) === url && (init?.method ?? 'GET').toUpperCase() === method,
  )
}

function staffGetCalls(fetchMock: ReturnType<typeof stubFetch>) {
  return fetchMock.mock.calls.filter(
    ([input, init]) =>
      String(input) === '/api/admin/events/1/staff' && (init?.method ?? 'GET') === 'GET',
  )
}

describe('StaffPanel', () => {
  it('lists staff with Chinese role labels and an add form for platform admins', async () => {
    stubFetch((url) => {
      if (url === '/api/auth/me') return jsonResponse(meResponse('platform_admin'))
      if (url === '/api/admin/events/1/staff') {
        return jsonResponse({
          staff: [
            sampleStaff(),
            sampleStaff({ user_id: 10, username: 'judge', role: 'referee' }),
          ],
        })
      }
      return undefined
    })

    renderPanel()

    const rootRow = (await screen.findByText('root')).closest('tr')
    expect(rootRow).not.toBeNull()
    expect(within(rootRow as HTMLElement).getByText('管理员')).toBeInTheDocument()
    const judgeRow = screen.getByText('judge').closest('tr')
    expect(judgeRow).not.toBeNull()
    expect(within(judgeRow as HTMLElement).getByText('裁判')).toBeInTheDocument()
    expect(await screen.findByLabelText('用户名')).toBeInTheDocument()
    expect(screen.getByLabelText('角色')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '添加 Staff' })).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: '删除' })).toHaveLength(2)
  })

  it('keeps the list read-only for event staff who are not platform admins', async () => {
    stubFetch((url) => {
      if (url === '/api/auth/me') return jsonResponse(meResponse('user'))
      if (url === '/api/admin/events/1/staff') {
        return jsonResponse({
          staff: [
            sampleStaff(),
            sampleStaff({ user_id: 10, username: 'judge', role: 'referee' }),
          ],
        })
      }
      return undefined
    })

    renderPanel()

    expect(await screen.findByText('root')).toBeInTheDocument()
    expect(screen.getByText('judge')).toBeInTheDocument()
    expect(
      await screen.findByText(/只有平台管理员可以添加或移除 Staff/),
    ).toBeInTheDocument()
    expect(screen.queryByLabelText('用户名')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '添加 Staff' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '删除' })).not.toBeInTheDocument()
  })

  it('adds a referee, clears the form and refreshes the list', async () => {
    const staff: StaffMember[] = [sampleStaff()]
    const fetchMock = stubFetch((url, init) => {
      if (url === '/api/auth/me') return jsonResponse(meResponse('platform_admin'))
      if (url === '/api/admin/events/1/staff' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse({ staff: [...staff] })
      }
      if (url === '/api/admin/events/1/staff' && init?.method === 'POST') {
        const body = JSON.parse(String(init.body)) as { username: string; role: 'admin' | 'referee' }
        const member = sampleStaff({ user_id: 10, username: body.username, role: body.role })
        staff.push(member)
        return jsonResponse(member, 201)
      }
      return undefined
    })

    renderPanel()

    await screen.findByText('root')
    fireEvent.change(screen.getByLabelText('用户名'), { target: { value: 'judge' } })
    fireEvent.change(screen.getByLabelText('角色'), { target: { value: 'referee' } })
    fireEvent.click(screen.getByRole('button', { name: '添加 Staff' }))

    await waitFor(() => expect(staffGetCalls(fetchMock)).toHaveLength(2))

    const call = calledWith(fetchMock, '/api/admin/events/1/staff', 'POST')
    expect(call).toBeTruthy()
    expect(JSON.parse(String(call?.[1]?.body))).toEqual({ username: 'judge', role: 'referee' })
    expect(await screen.findByText('judge')).toBeInTheDocument()
    expect(screen.getByLabelText('用户名')).toHaveValue('')
  })

  it('removes a staff member after confirmation and refreshes the list', async () => {
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValue(true)
    let staff: StaffMember[] = [
      sampleStaff(),
      sampleStaff({ user_id: 10, username: 'judge', role: 'referee' }),
    ]
    const fetchMock = stubFetch((url, init) => {
      if (url === '/api/auth/me') return jsonResponse(meResponse('platform_admin'))
      if (url === '/api/admin/events/1/staff' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse({ staff: [...staff] })
      }
      if (url === '/api/admin/events/1/staff/10' && init?.method === 'DELETE') {
        staff = staff.filter((member) => member.user_id !== 10)
        return new Response(null, { status: 204 })
      }
      return undefined
    })

    renderPanel()

    const judgeRow = (await screen.findByText('judge')).closest('tr')
    expect(judgeRow).not.toBeNull()
    fireEvent.click(within(judgeRow as HTMLElement).getByRole('button', { name: '删除' }))

    expect(confirmSpy).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(staffGetCalls(fetchMock)).toHaveLength(2))
    expect(calledWith(fetchMock, '/api/admin/events/1/staff/10', 'DELETE')).toBeTruthy()
    await waitFor(() => expect(screen.queryByText('judge')).not.toBeInTheDocument())
    expect(screen.getByText('root')).toBeInTheDocument()
  })

  it('shows the API error and keeps the input when adding fails', async () => {
    stubFetch((url, init) => {
      if (url === '/api/auth/me') return jsonResponse(meResponse('platform_admin'))
      if (url === '/api/admin/events/1/staff' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse({ staff: [] })
      }
      if (url === '/api/admin/events/1/staff' && init?.method === 'POST') {
        return jsonResponse(
          { error: { code: 'user_not_found', message: '用户不存在' } },
          404,
        )
      }
      return undefined
    })

    renderPanel()

    expect(await screen.findByText('还没有 Staff 成员。')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('用户名'), { target: { value: 'ghost' } })
    fireEvent.click(screen.getByRole('button', { name: '添加 Staff' }))

    expect(await screen.findByText('用户不存在')).toBeInTheDocument()
    expect(screen.getByLabelText('用户名')).toHaveValue('ghost')
  })

  it('shows the API error when removal fails', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    stubFetch((url, init) => {
      if (url === '/api/auth/me') return jsonResponse(meResponse('platform_admin'))
      if (url === '/api/admin/events/1/staff' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse({ staff: [sampleStaff()] })
      }
      if (url === '/api/admin/events/1/staff/9' && init?.method === 'DELETE') {
        return jsonResponse(
          { error: { code: 'staff_not_found', message: '该用户不是赛事 staff' } },
          404,
        )
      }
      return undefined
    })

    renderPanel()

    fireEvent.click(await screen.findByRole('button', { name: '删除' }))

    expect(await screen.findByText('该用户不是赛事 staff')).toBeInTheDocument()
    expect(screen.getByText('root')).toBeInTheDocument()
  })

  it('shows a load error and retries the staff list', async () => {
    let attempts = 0
    const fetchMock = stubFetch((url) => {
      if (url === '/api/auth/me') return jsonResponse(meResponse('platform_admin'))
      if (url === '/api/admin/events/1/staff') {
        attempts += 1
        return attempts === 1
          ? jsonResponse({ error: { code: 'internal', message: '服务器错误' } }, 500)
          : jsonResponse({ staff: [sampleStaff()] })
      }
      return undefined
    })

    renderPanel()

    expect(await screen.findByText('服务器错误')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '重试' }))

    expect(await screen.findByText('root')).toBeInTheDocument()
    expect(staffGetCalls(fetchMock)).toHaveLength(2)
  })
})
