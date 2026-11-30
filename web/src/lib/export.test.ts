import { afterEach, describe, expect, it, vi } from 'vitest'
import { exportApi } from './export'

describe('exportApi', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('fetches the submissions CSV path', async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response('a,b\n', { status: 200 }))
    vi.stubGlobal('fetch', fetchMock)
    await exportApi.submissions(7)
    expect(fetchMock.mock.calls[0][0]).toBe('/api/admin/events/7/export/submissions.csv')
  })
})
