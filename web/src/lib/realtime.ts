import type { RealtimeMessage, RealtimeTopic } from './types'

export type RealtimeStatus = 'connecting' | 'open' | 'reconnecting' | 'closed'

export function wsURL(
  eventId: number,
  topics: RealtimeTopic[],
  options: { token?: string; since?: number } = {},
): string {
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
  const params = new URLSearchParams({
    event_id: String(eventId),
    topics: topics.join(','),
  })
  if (options.token) params.set('token', options.token)
  if (options.since && options.since > 0) params.set('since', String(options.since))
  return `${proto}//${window.location.host}/api/ws?${params.toString()}`
}

export type RealtimeOptions = {
  url: string
  onMessage: (msg: RealtimeMessage) => void
  onStatus?: (status: RealtimeStatus) => void
  wsFactory?: (url: string) => WebSocket
  baseDelayMs?: number
  maxDelayMs?: number
}

export function connectRealtime(options: RealtimeOptions) {
  const factory = options.wsFactory ?? ((url: string) => new WebSocket(url))
  const baseDelay = options.baseDelayMs ?? 500
  const maxDelay = options.maxDelayMs ?? 10_000
  let socket: WebSocket | null = null
  let closed = false
  let attempt = 0
  let seq = 0
  let timer: ReturnType<typeof setTimeout> | undefined

  const open = () => {
    options.onStatus?.(attempt === 0 ? 'connecting' : 'reconnecting')
    const url = new URL(options.url, window.location.origin)
    if (url.protocol === 'http:') url.protocol = 'ws:'
    if (url.protocol === 'https:') url.protocol = 'wss:'
    if (seq > 0) url.searchParams.set('since', String(seq))
    socket = factory(url.toString())
    socket.onopen = () => {
      attempt = 0
      options.onStatus?.('open')
    }
    socket.onmessage = (event) => {
      let msg: RealtimeMessage
      try {
        msg = JSON.parse(String(event.data)) as RealtimeMessage
      } catch {
        return
      }
      if (msg.type === 'snapshot') {
        seq = Math.max(seq, msg.seq)
      } else if (msg.type === 'event') {
        if (msg.seq <= seq) return
        seq = msg.seq
      }
      options.onMessage(msg)
    }
    socket.onerror = () => socket?.close()
    socket.onclose = () => {
      if (closed) {
        options.onStatus?.('closed')
        return
      }
      attempt += 1
      const delay = Math.min(maxDelay, baseDelay * 2 ** (attempt - 1))
      options.onStatus?.('reconnecting')
      timer = setTimeout(open, delay + Math.floor(Math.random() * 250))
    }
  }

  open()

  return {
    lastSeq: () => seq,
    close() {
      closed = true
      if (timer !== undefined) clearTimeout(timer)
      socket?.close()
      options.onStatus?.('closed')
    },
  }
}
