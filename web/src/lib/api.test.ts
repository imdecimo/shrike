import { afterEach, describe, expect, it, vi } from 'vitest'
import { api, ApiError, apiText, setCSRFToken } from './api'

describe('api client', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
    setCSRFToken('')
  })

  it('adds the CSRF header on unsafe methods', async () => {
    setCSRFToken('csrf-123')
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    )
    vi.stubGlobal('fetch', fetchMock)

    await api('/submissions', { method: 'POST', body: JSON.stringify({ flag: 'x' }) })

    const init = fetchMock.mock.calls[0][1] as RequestInit
    expect(new Headers(init.headers).get('X-CSRF-Token')).toBe('csrf-123')
    expect(init.credentials).toBe('include')
  })

  it('does not add the CSRF header on GET', async () => {
    setCSRFToken('csrf-123')
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    )
    vi.stubGlobal('fetch', fetchMock)

    await api('/auth/me')
    const init = fetchMock.mock.calls[0][1] as RequestInit
    expect(new Headers(init.headers).get('X-CSRF-Token')).toBeNull()
  })

  it('turns the error envelope into an ApiError', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({ error: { code: 'internal_error', message: '服务器内部错误' } }),
          {
            status: 500,
            headers: { 'Content-Type': 'application/json' },
          },
        ),
      ),
    )

    const error = await api('/auth/me').catch((err: unknown) => err)

    expect(error).toBeInstanceOf(ApiError)
    expect(error).toMatchObject({ status: 500, code: 'internal_error', message: '服务器内部错误' })
  })

  it('falls back to the status text for a non-JSON error body', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(new Response('bad gateway', { status: 502 })),
    )

    const error = await api('/auth/me').catch((err: unknown) => err)

    expect(error).toBeInstanceOf(ApiError)
    expect(error).toMatchObject({ status: 502, code: 'http_error' })
  })

  it('parses the error envelope', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ error: { code: 'event_not_editable', message: '赛事当前状态不允许修改' } }), {
        status: 409,
        headers: { 'Content-Type': 'application/json' },
      }),
    )
    vi.stubGlobal('fetch', fetchMock)
    await expect(api('/admin/events/1')).rejects.toMatchObject({
      status: 409,
      code: 'event_not_editable',
    })
  })

  it('attaches field errors from the error body', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({
            error: { code: 'invalid_event', message: '赛事参数不合法' },
            fields: [{ field: 'name', message: '赛事名称不能为空' }],
          }),
          { status: 400, headers: { 'Content-Type': 'application/json' } },
        ),
      ),
    )

    const error = await api('/admin/events', { method: 'POST', body: '{}' }).catch(
      (err: unknown) => err,
    )

    expect(error).toBeInstanceOf(ApiError)
    expect(error).toMatchObject({
      status: 400,
      code: 'invalid_event',
      fields: [{ field: 'name', message: '赛事名称不能为空' }],
    })
    expect((error as ApiError).checks).toBeUndefined()
  })

  it('attaches preflight checks from the error body', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({
            error: { code: 'preflight_failed', message: '预检未通过，请修正后重试' },
            checks: [{ name: 'public_host', ok: false, message: 'PUBLIC_HOST 未配置' }],
          }),
          { status: 400, headers: { 'Content-Type': 'application/json' } },
        ),
      ),
    )

    const error = await api('/admin/events/1/transition', {
      method: 'POST',
      body: JSON.stringify({ action: 'preflight' }),
    }).catch((err: unknown) => err)

    expect(error).toBeInstanceOf(ApiError)
    expect((error as ApiError).checks).toEqual([
      { name: 'public_host', ok: false, message: 'PUBLIC_HOST 未配置' },
    ])
  })

  it('returns text for CSV responses', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response('username,password,team\nalice,pw,Blue\n', {
        status: 201,
        headers: { 'Content-Type': 'text/csv' },
      }),
    )
    vi.stubGlobal('fetch', fetchMock)
    await expect(apiText('/admin/events/1/teams/import', { method: 'POST', body: 'x' })).resolves.toContain('alice')
  })

  it('shares the error envelope handling with apiText', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({ error: { code: 'invalid_csv', message: 'CSV 第 2 行格式错误' } }),
          { status: 400, headers: { 'Content-Type': 'application/json' } },
        ),
      ),
    )

    await expect(
      apiText('/admin/events/1/teams/import', { method: 'POST', body: 'x' }),
    ).rejects.toMatchObject({ status: 400, code: 'invalid_csv' })
  })

  it('resolves undefined for a 204 response', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(null, { status: 204 })))

    await expect(api('/admin/events/1', { method: 'DELETE' })).resolves.toBeUndefined()
  })

  it('returns empty text for a 204 response', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(null, { status: 204 })))

    await expect(apiText('/admin/events/1', { method: 'DELETE' })).resolves.toBe('')
  })

  it('does not set a JSON content type for FormData bodies', async () => {
    setCSRFToken('csrf-123')
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ avatar_url: '/uploads/avatars/a.png' }), {
        status: 201,
        headers: { 'Content-Type': 'application/json' },
      }),
    )
    vi.stubGlobal('fetch', fetchMock)

    const form = new FormData()
    form.set('file', new File([new Uint8Array([1, 2, 3])], 'a.png', { type: 'image/png' }))
    await api('/account/avatar', { method: 'POST', body: form })

    const init = fetchMock.mock.calls[0][1] as RequestInit
    expect(init.body).toBeInstanceOf(FormData)
    expect(new Headers(init.headers).has('Content-Type')).toBe(false)
    expect(new Headers(init.headers).get('X-CSRF-Token')).toBe('csrf-123')
  })

  it('still sets a JSON content type for string bodies', async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response('{}', { status: 200 }))
    vi.stubGlobal('fetch', fetchMock)

    await api('/auth/password', { method: 'POST', body: JSON.stringify({ current_password: 'a' }) })

    const init = fetchMock.mock.calls[0][1] as RequestInit
    expect(new Headers(init.headers).get('Content-Type')).toBe('application/json')
  })
})
