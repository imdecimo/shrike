import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { downloadText } from '@/lib/download'
import type { EventStatus, Team } from '@/lib/types'
import { TeamsPanel } from './TeamsPanel'

// 保留真实的下载实现作为默认行为，用例可按需让 downloadText 抛错。
vi.mock('@/lib/download', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/download')>()
  return { ...actual, downloadText: vi.fn(actual.downloadText) }
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  Reflect.deleteProperty(URL, 'createObjectURL')
  Reflect.deleteProperty(URL, 'revokeObjectURL')
})

function sampleTeam(overrides: Partial<Team> = {}): Team {
  return {
    id: 5,
    event_id: 1,
    name: 'Alpha',
    affiliation: '计算机学院',
    invite_code: 'invite-alpha',
    status: 'pending',
    member_count: 3,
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

function mockDownload() {
  const createObjectURL = vi.fn((_blob: Blob) => 'blob:credentials')
  const revokeObjectURL = vi.fn()
  Object.defineProperty(URL, 'createObjectURL', {
    configurable: true,
    writable: true,
    value: createObjectURL,
  })
  Object.defineProperty(URL, 'revokeObjectURL', {
    configurable: true,
    writable: true,
    value: revokeObjectURL,
  })
  const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
  return { createObjectURL, revokeObjectURL, click }
}

function renderPanel(status: EventStatus = 'registration', canManage = true) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <TeamsPanel eventId={1} status={status} canManage={canManage} />
    </QueryClientProvider>,
  )
}

function calledWith(fetchMock: ReturnType<typeof stubFetch>, url: string, method: string) {
  return fetchMock.mock.calls.find(
    ([input, init]) =>
      String(input) === url && (init?.method ?? 'GET').toUpperCase() === method,
  )
}

function selectFile(csv: string) {
  const input = screen.getByLabelText('导入队伍 CSV')
  const file = new File([csv], 'teams.csv', { type: 'text/csv' })
  fireEvent.change(input, { target: { files: [file] } })
  return file
}

describe('TeamsPanel', () => {
  it('lists teams with membership, status and invite codes', async () => {
    stubFetch((url) =>
      url === '/api/admin/events/1/teams'
        ? jsonResponse({
            teams: [
              sampleTeam(),
              sampleTeam({
                id: 6,
                name: 'Beta',
                affiliation: '软件学院',
                invite_code: 'invite-beta',
                status: 'approved',
                member_count: 4,
              }),
            ],
          })
        : undefined,
    )

    renderPanel()

    expect(await screen.findByText('Alpha')).toBeInTheDocument()
    expect(screen.getByText('计算机学院')).toBeInTheDocument()
    expect(screen.getByText('invite-alpha')).toBeInTheDocument()
    expect(screen.getByText('待审核')).toBeInTheDocument()
    expect(screen.getByText('3')).toBeInTheDocument()
    expect(screen.getByText('Beta')).toBeInTheDocument()
    expect(screen.getByText('已通过')).toBeInTheDocument()
    expect(screen.getByText('4')).toBeInTheDocument()
  })

  it('approves a pending team and refreshes the list', async () => {
    const fetchMock = stubFetch((url, init) => {
      if (url === '/api/admin/events/1/teams' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse({ teams: [sampleTeam()] })
      }
      if (url === '/api/admin/events/1/teams/5' && init?.method === 'PATCH') {
        return jsonResponse(sampleTeam({ status: 'approved' }))
      }
      return undefined
    })

    renderPanel()

    fireEvent.click(await screen.findByRole('button', { name: '通过' }))

    await waitFor(() =>
      expect(calledWith(fetchMock, '/api/admin/events/1/teams/5', 'PATCH')).toBeTruthy(),
    )
    const call = calledWith(fetchMock, '/api/admin/events/1/teams/5', 'PATCH')
    expect(JSON.parse(String(call?.[1]?.body))).toEqual({ status: 'approved' })
    await waitFor(() =>
      expect(
        fetchMock.mock.calls.filter(
          ([input, init]) =>
            String(input) === '/api/admin/events/1/teams' &&
            (init?.method ?? 'GET') === 'GET',
        ),
      ).toHaveLength(2),
    )
  })

  it('rejects a pending team with PATCH', async () => {
    const fetchMock = stubFetch((url, init) => {
      if (url === '/api/admin/events/1/teams' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse({ teams: [sampleTeam()] })
      }
      if (url === '/api/admin/events/1/teams/5' && init?.method === 'PATCH') {
        return jsonResponse(sampleTeam({ status: 'rejected' }))
      }
      return undefined
    })

    renderPanel()

    fireEvent.click(await screen.findByRole('button', { name: '拒绝' }))

    await waitFor(() =>
      expect(calledWith(fetchMock, '/api/admin/events/1/teams/5', 'PATCH')).toBeTruthy(),
    )
    const call = calledWith(fetchMock, '/api/admin/events/1/teams/5', 'PATCH')
    expect(JSON.parse(String(call?.[1]?.body))).toEqual({ status: 'rejected' })
  })

  it('imports a CSV roster and downloads the returned credentials', async () => {
    const credentials = 'username,password,team\ncaptain,secret,Alpha\n'
    const fetchMock = stubFetch((url, init) => {
      if (url === '/api/admin/events/1/teams' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse({ teams: [] })
      }
      if (url === '/api/admin/events/1/teams/import' && init?.method === 'POST') {
        return new Response(credentials, {
          status: 201,
          headers: { 'Content-Type': 'text/csv; charset=utf-8' },
        })
      }
      return undefined
    })
    const download = mockDownload()

    renderPanel('draft')

    selectFile('team_name,affiliation,captain_username,member_usernames\nAlpha,计算机学院,captain,\n')

    expect(await screen.findByText(/凭据文件已下载/)).toBeInTheDocument()

    const call = calledWith(fetchMock, '/api/admin/events/1/teams/import', 'POST')
    expect(call).toBeTruthy()
    expect(call?.[1]?.body).toBe(
      'team_name,affiliation,captain_username,member_usernames\nAlpha,计算机学院,captain,\n',
    )
    expect(new Headers(call?.[1]?.headers).get('Content-Type')).toBe('text/csv')

    expect(download.createObjectURL).toHaveBeenCalledTimes(1)
    const blob = download.createObjectURL.mock.calls[0]?.[0] as Blob
    expect(blob.type).toBe('text/csv;charset=utf-8')
    expect(await blob.text()).toBe(credentials)
    expect(download.click).toHaveBeenCalledTimes(1)
    // revoke 推迟到当前任务之后，避免真实浏览器取消下载。
    await waitFor(() =>
      expect(download.revokeObjectURL).toHaveBeenCalledWith('blob:credentials'),
    )
  })

  it('shows the API error and its row fields without downloading', async () => {
    const fetchMock = stubFetch((url, init) => {
      if (url === '/api/admin/events/1/teams' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse({ teams: [] })
      }
      if (url === '/api/admin/events/1/teams/import' && init?.method === 'POST') {
        return jsonResponse(
          {
            error: { code: 'invalid_csv', message: 'CSV 内容有误' },
            fields: [{ row: 3, field: 'team_name', message: '队名不能为空' }],
          },
          400,
        )
      }
      return undefined
    })
    const download = mockDownload()

    renderPanel('registration')

    selectFile('team_name,affiliation,captain_username,member_usernames\n,计算机学院,captain,\n')

    expect(await screen.findByText('CSV 内容有误')).toBeInTheDocument()
    expect(screen.getByText('第 3 行 队名：队名不能为空')).toBeInTheDocument()
    expect(
      calledWith(fetchMock, '/api/admin/events/1/teams/import', 'POST'),
    ).toBeTruthy()
    expect(download.createObjectURL).not.toHaveBeenCalled()
    expect(download.click).not.toHaveBeenCalled()
    expect(screen.queryByText(/凭据文件已下载/)).not.toBeInTheDocument()
  })

  it('shows import guidance and keeps approval for registration only', async () => {
    stubFetch((url) =>
      url === '/api/admin/events/1/teams'
        ? jsonResponse({ teams: [sampleTeam()] })
        : undefined,
    )

    renderPanel('draft')

    expect(await screen.findByText('Alpha')).toBeInTheDocument()
    expect(screen.getByLabelText('导入队伍 CSV')).toBeInTheDocument()
    expect(screen.getByText(/team_name,affiliation,captain_username,member_usernames/)).toBeInTheDocument()
    expect(screen.getByText(/200 个账号/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '通过' })).not.toBeInTheDocument()
    expect(screen.getByText(/只有报名中的赛事可以审批队伍/)).toBeInTheDocument()
  })

  it('stays read-only outside draft and registration', async () => {
    stubFetch((url) =>
      url === '/api/admin/events/1/teams'
        ? jsonResponse({ teams: [sampleTeam()] })
        : undefined,
    )

    renderPanel('running')

    expect(await screen.findByText('Alpha')).toBeInTheDocument()
    expect(screen.queryByLabelText('导入队伍 CSV')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '通过' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '拒绝' })).not.toBeInTheDocument()
    expect(screen.getByText(/赛事当前状态不可导入或审批队伍/)).toBeInTheDocument()
  })

  it('hides import and approval for a read-only viewer', async () => {
    stubFetch((url) =>
      url === '/api/admin/events/1/teams'
        ? jsonResponse({ teams: [sampleTeam()] })
        : undefined,
    )

    renderPanel('registration', false)

    expect(await screen.findByText('Alpha')).toBeInTheDocument()
    expect(screen.getByText(/裁判可以查看队伍名单/)).toBeInTheDocument()
    expect(screen.queryByLabelText('导入队伍 CSV')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '通过' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '拒绝' })).not.toBeInTheDocument()
    expect(screen.queryByText(/只有报名中的赛事可以审批队伍/)).not.toBeInTheDocument()
  })

  it('keeps the import result when the credential download fails and offers a retry', async () => {
    const credentials = 'username,password,team\ncaptain,secret,Alpha\n'
    const downloadTextMock = vi.mocked(downloadText)
    downloadTextMock.mockClear()
    downloadTextMock.mockImplementationOnce(() => {
      throw new Error('下载被浏览器拦截')
    })
    const fetchMock = stubFetch((url, init) => {
      if (url === '/api/admin/events/1/teams' && (init?.method ?? 'GET') === 'GET') {
        return jsonResponse({ teams: [] })
      }
      if (url === '/api/admin/events/1/teams/import' && init?.method === 'POST') {
        return new Response(credentials, {
          status: 201,
          headers: { 'Content-Type': 'text/csv; charset=utf-8' },
        })
      }
      return undefined
    })

    renderPanel('draft')

    selectFile('team_name,affiliation,captain_username,member_usernames\nAlpha,计算机学院,captain,\n')

    expect(
      await screen.findByText('队伍已导入，但凭据文件下载失败，请点击重新下载。'),
    ).toBeInTheDocument()
    expect(
      calledWith(fetchMock, '/api/admin/events/1/teams/import', 'POST'),
    ).toBeTruthy()
    expect(screen.queryByText(/凭据文件已下载/)).not.toBeInTheDocument()

    downloadTextMock.mockImplementationOnce(() => {})
    fireEvent.click(screen.getByRole('button', { name: '重新下载凭据' }))

    expect(await screen.findByText(/凭据文件已重新下载/)).toBeInTheDocument()
    expect(downloadTextMock).toHaveBeenCalledTimes(2)
    expect(downloadTextMock).toHaveBeenLastCalledWith('credentials.csv', credentials)
    expect(screen.queryByRole('button', { name: '重新下载凭据' })).not.toBeInTheDocument()
  })
})
