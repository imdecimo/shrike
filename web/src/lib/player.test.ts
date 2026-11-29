import { afterEach, describe, expect, it, vi } from 'vitest'
import { playerApi } from './player'

function jsonResponse(body: unknown) {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { 'Content-Type': 'application/json' },
  })
}

describe('playerApi', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('reads the player event', async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse({ id: 7, status: 'registration' }))
    vi.stubGlobal('fetch', fetchMock)
    await playerApi.event()
    expect(fetchMock.mock.calls[0][0]).toBe('/api/player/event')
  })

  it('posts a flag submission', async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse({ accepted: true, points: 50, round_seq: 3 }))
    vi.stubGlobal('fetch', fetchMock)
    await playerApi.submit('flag{abc}')
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe('/api/submissions')
    expect(init.method).toBe('POST')
    expect(init.body).toBe(JSON.stringify({ flag: 'flag{abc}' }))
  })

  it('posts a batch of flags', async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse({ results: [] }))
    vi.stubGlobal('fetch', fetchMock)
    await playerApi.submitBatch(['flag{a}', 'flag{b}'])
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe('/api/submissions/batch')
    expect(init.body).toBe(JSON.stringify({ flags: ['flag{a}', 'flag{b}'] }))
  })
})
