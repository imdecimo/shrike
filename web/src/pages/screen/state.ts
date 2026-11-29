import type {
  BulletinRow,
  BulletinsPayload,
  CheckState,
  GameboxState,
  GameboxesPayload,
  RealtimeMessage,
  RoundPayload,
  ScoreboardPayload,
  ScorePoint,
  SubmissionRow,
  SubmissionsPayload,
} from '@/lib/types'

export type ScreenState = {
  scoreboard: ScoreboardPayload
  gameboxes: Record<number, GameboxState>
  checks: Record<number, CheckState>
  submissions: SubmissionRow[]
  bulletins: BulletinRow[]
  round: RoundPayload
  history: ScorePoint[]
}

export const initialScreenState: ScreenState = {
  scoreboard: { round_seq: 0, mode: 'fixed', scores: [] },
  gameboxes: {},
  checks: {},
  submissions: [],
  bulletins: [],
  round: { event_status: 'draft', round: null },
  history: [],
}

function mapByID<T extends { id: number }>(rows: T[]): Record<number, T> {
  return Object.fromEntries(rows.map((row) => [row.id, row]))
}

const HISTORY_ROUND_LIMIT = 30

function capHistory(points: ScorePoint[]): ScorePoint[] {
  const rounds = new Set<number>()
  let start = points.length
  for (let i = points.length - 1; i >= 0; i -= 1) {
    rounds.add(points[i]!.round_seq)
    if (rounds.size > HISTORY_ROUND_LIMIT) {
      start = i + 1
      break
    }
    start = i
  }
  return start === 0 ? points : points.slice(start)
}

export function applyMessage(state: ScreenState, msg: RealtimeMessage): ScreenState {
  if (msg.type === 'error') {
    return state
  }
  switch (msg.topic) {
    case 'scoreboard': {
      const data = msg.data as ScoreboardPayload
      if (msg.type === 'snapshot') {
        return {
          ...state,
          scoreboard: { ...data, scores: data.scores ?? [] },
          history: capHistory(data.history ?? []),
        }
      }
      if (!data.scores) {
        return state
      }
      const points = data.scores.map((row) => ({
        round_seq: data.round_seq,
        team_id: row.team_id,
        cumulative_total: row.live_total,
      }))
      const kept = state.history.filter((point) => point.round_seq !== data.round_seq)
      return {
        ...state,
        scoreboard: { ...data, history: undefined },
        history: capHistory([...kept, ...points]),
      }
    }
    case 'gameboxes': {
      const data = msg.data as GameboxesPayload
      if (msg.type === 'snapshot') {
        return {
          ...state,
          gameboxes: mapByID(data.gameboxes ?? []),
          checks: Object.fromEntries((data.checks ?? []).map((c) => [c.gamebox_id, c])),
        }
      }
      const gameboxes = { ...state.gameboxes }
      for (const box of data.gameboxes ?? []) gameboxes[box.id] = box
      const checks = { ...state.checks }
      for (const check of data.checks ?? []) checks[check.gamebox_id] = check
      return { ...state, gameboxes, checks }
    }
    case 'submissions': {
      const data = msg.data as SubmissionsPayload
      if (msg.type === 'snapshot') {
        return { ...state, submissions: (data.submissions ?? []).slice(0, 20) }
      }
      const incoming = data.submissions ?? []
      const seen = new Set(incoming.map((row) => row.id))
      const merged = [...incoming, ...state.submissions.filter((row) => !seen.has(row.id))]
      return { ...state, submissions: merged.slice(0, 20) }
    }
    case 'bulletins': {
      const data = msg.data as BulletinsPayload
      if (msg.type === 'snapshot') {
        return { ...state, bulletins: data.bulletins ?? [] }
      }
      let bulletins = state.bulletins.filter((item) => item.id !== data.deleted_id)
      for (const item of data.bulletins ?? []) {
        bulletins = [item, ...bulletins.filter((existing) => existing.id !== item.id)]
      }
      return { ...state, bulletins: bulletins.slice(0, 20) }
    }
    case 'round':
      return { ...state, round: msg.data as RoundPayload }
    default:
      return state
  }
}
