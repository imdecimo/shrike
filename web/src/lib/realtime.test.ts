import { afterEach, describe, expect, it, vi } from 'vitest'
import { connectRealtime, wsURL } from './realtime'
import type { RealtimeMessage } from './types'

class FakeSocket {
  static instances: FakeSocket[] = []
  url: string
  onopen: (() => void) | null = null
  onmessage: ((event: { data: string }) => void) | null = null
  onclose: (() => void) | null = null
  onerror: (() => void) | null = null
  closed = false

  constructor(url: string) {
    this.url = url
    FakeSocket.instances.push(this)
  }
  close() {
    this.closed = true
  }
  emit(msg: RealtimeMessage) {
    this.onmessage?.({ data: JSON.stringify(msg) })
  }
  drop() {
    this.onclose?.()
  }
}

const factory = (url: string) => new FakeSocket(url) as unknown as WebSocket

describe('connectRealtime', () => {
  afterEach(() => {
    FakeSocket.instances = []
    vi.useRealTimers()
  })

  it('drops duplicate events and reconnects with since', () => {
    vi.useFakeTimers()
    const received: RealtimeMessage[] = []
    const client = connectRealtime({
      url: '/api/ws?event_id=1&topics=round',
      onMessage: (msg) => received.push(msg),
      wsFactory: factory,
    })
    const first = FakeSocket.instances[0]!
    first.onopen?.()
    first.emit({ type: 'snapshot', topic: 'round', seq: 5, data: {}, at: '' })
    first.emit({ type: 'event', topic: 'round', seq: 5, data: {}, at: '' })
    first.emit({ type: 'event', topic: 'round', seq: 6, data: {}, at: '' })
    expect(received).toHaveLength(2)

    first.drop()
    vi.advanceTimersByTime(900)
    expect(FakeSocket.instances).toHaveLength(2)
    expect(FakeSocket.instances[1]!.url).toContain('since=6')
    client.close()
  })

  it('adopts a lower snapshot seq after a server restart', () => {
    vi.useFakeTimers()
    const received: RealtimeMessage[] = []
    const client = connectRealtime({
      url: '/api/ws?event_id=1&topics=round',
      onMessage: (msg) => received.push(msg),
      wsFactory: factory,
    })
    const first = FakeSocket.instances[0]!
    first.onopen?.()
    first.emit({ type: 'snapshot', topic: 'round', seq: 10, data: {}, at: '' })
    // The server restarted: its seq is now behind what this client had seen.
    first.emit({ type: 'snapshot', topic: 'round', seq: 3, data: {}, at: '' })
    first.emit({ type: 'event', topic: 'round', seq: 4, data: {}, at: '' })
    expect(received.map((msg) => msg.seq)).toEqual([10, 3, 4])
    client.close()
  })

  it('does not reconnect after close', () => {
    vi.useFakeTimers()
    const client = connectRealtime({
      url: '/api/ws?event_id=1&topics=round',
      onMessage: () => {},
      wsFactory: factory,
    })
    client.close()
    FakeSocket.instances[0]!.drop()
    vi.advanceTimersByTime(5000)
    expect(FakeSocket.instances).toHaveLength(1)
  })

  it('closes only the socket that errored', () => {
    vi.useFakeTimers()
    const client = connectRealtime({
      url: '/api/ws?event_id=1&topics=round',
      onMessage: () => {},
      wsFactory: factory,
    })
    const first = FakeSocket.instances[0]!
    first.onerror?.()
    expect(first.closed).toBe(true)

    first.drop()
    vi.advanceTimersByTime(900)
    const second = FakeSocket.instances[1]!

    first.onerror?.()
    expect(second.closed).toBe(false)
    client.close()
  })
})

describe('wsURL', () => {
  it('builds the screen socket url', () => {
    const url = wsURL(7, ['scoreboard', 'round'], { token: 'abc', since: 12 })
    expect(url).toContain('/api/ws?')
    expect(url).toContain('event_id=7')
    expect(url).toContain('topics=scoreboard%2Cround')
    expect(url).toContain('token=abc')
    expect(url).toContain('since=12')
  })
})
