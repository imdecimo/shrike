import { describe, expect, it } from 'vitest'
import type {
  BulletinRow,
  CheckState,
  GameboxState,
  RealtimeMessage,
  RealtimeTopic,
  ScorePoint,
  ScoreRow,
  SubmissionRow,
} from '@/lib/types'
import { applyMessage, initialScreenState } from './state'

function snapshot(topic: RealtimeTopic, data: unknown, seq = 1): RealtimeMessage {
  return { type: 'snapshot', topic, seq, data, at: '' }
}

function event(topic: RealtimeTopic, data: unknown, seq = 2): RealtimeMessage {
  return { type: 'event', topic, seq, data, at: '' }
}

const boxRed: GameboxState = {
  id: 1,
  team_id: 10,
  team_name: 'Red',
  target_id: 100,
  target_name: 'shop',
  status: 'running',
}

const boxBlue: GameboxState = {
  id: 2,
  team_id: 20,
  team_name: 'Blue',
  target_id: 100,
  target_name: 'shop',
  status: 'running',
}

const checkRed: CheckState = { gamebox_id: 1, status: 'ok', checked_at: '2026-11-29T02:00:00Z' }
const checkBlue: CheckState = { gamebox_id: 2, status: 'ok', checked_at: '2026-11-29T02:00:05Z' }

const scoreRed: ScoreRow = {
  team_id: 10,
  team_name: 'Red',
  live_attack: 300,
  live_total: 1200,
  rank: 1,
}
const scoreBlue: ScoreRow = {
  team_id: 20,
  team_name: 'Blue',
  live_attack: 200,
  live_total: 900,
  rank: 2,
}

const pointRed: ScorePoint = { round_seq: 1, team_id: 10, cumulative_total: 1100 }
const pointBlue: ScorePoint = { round_seq: 1, team_id: 20, cumulative_total: 800 }

const bulletinNotice: BulletinRow = {
  id: 1,
  title: '维护通知',
  body: '五分钟后重启',
  severity: 'warning',
  published_at: '2026-11-29T01:00:00Z',
}
const bulletinInfo: BulletinRow = {
  id: 2,
  title: '欢迎',
  body: '比赛开始',
  severity: 'info',
  published_at: '2026-11-29T01:05:00Z',
}

const submissionOne: SubmissionRow = {
  id: 1,
  round_seq: 1,
  submitter_team_id: 10,
  submitter_team_name: 'Red',
  victim_team_name: 'Blue',
  target_name: 'shop',
  points: 100,
  created_at: '2026-11-29T02:10:00Z',
}

const submissionTwo: SubmissionRow = {
  id: 2,
  round_seq: 1,
  submitter_team_id: 20,
  submitter_team_name: 'Blue',
  victim_team_name: 'Red',
  target_name: 'blog',
  points: 50,
  created_at: '2026-11-29T02:11:00Z',
}

describe('applyMessage snapshots', () => {
  it('replaces topic state wholesale', () => {
    const seeded = applyMessage(
      initialScreenState,
      snapshot('gameboxes', {
        gameboxes: [boxRed, boxBlue],
        checks: [checkRed, checkBlue],
      }),
    )
    const replaced = applyMessage(
      seeded,
      snapshot('gameboxes', { gameboxes: [boxRed], checks: [checkRed] }, 3),
    )

    expect(replaced.gameboxes).toEqual({ 1: boxRed })
    expect(replaced.checks).toEqual({ 1: checkRed })
  })

  it('turns gamebox arrays into maps and keeps payload history', () => {
    const state = applyMessage(
      initialScreenState,
      snapshot('gameboxes', {
        gameboxes: [boxRed, boxBlue],
        checks: [checkRed, checkBlue],
      }),
    )
    expect(state.gameboxes).toEqual({ 1: boxRed, 2: boxBlue })
    expect(state.checks).toEqual({ 1: checkRed, 2: checkBlue })

    const scored = applyMessage(
      state,
      snapshot('scoreboard', {
        round_seq: 1,
        mode: 'fixed',
        scores: [scoreRed, scoreBlue],
        history: [pointRed, pointBlue],
      }),
    )
    expect(scored.scoreboard.round_seq).toBe(1)
    expect(scored.scoreboard.scores).toEqual([scoreRed, scoreBlue])
    expect(scored.history).toEqual([pointRed, pointBlue])
  })

  it('treats missing fields in a snapshot as empty', () => {
    const seeded = applyMessage(
      initialScreenState,
      snapshot('bulletins', { bulletins: [bulletinNotice] }),
    )
    const cleared = applyMessage(seeded, snapshot('bulletins', {}, 3))
    expect(cleared.bulletins).toEqual([])

    const submissionsSeeded = applyMessage(
      initialScreenState,
      snapshot('submissions', { submissions: [submissionOne] }),
    )
    const submissionsCleared = applyMessage(submissionsSeeded, snapshot('submissions', {}, 3))
    expect(submissionsCleared.submissions).toEqual([])
  })
})

describe('applyMessage scoreboard events', () => {
  it('appends one history point per score row at the event round', () => {
    const seeded = applyMessage(
      initialScreenState,
      snapshot('scoreboard', {
        round_seq: 1,
        mode: 'fixed',
        scores: [scoreRed, scoreBlue],
        history: [pointRed, pointBlue],
      }),
    )
    const next = applyMessage(
      seeded,
      event('scoreboard', { round_seq: 2, mode: 'fixed', scores: [scoreRed, scoreBlue] }),
    )

    expect(next.history).toEqual([
      pointRed,
      pointBlue,
      { round_seq: 2, team_id: 10, cumulative_total: 1200 },
      { round_seq: 2, team_id: 20, cumulative_total: 900 },
    ])
    expect(next.scoreboard.scores).toEqual([scoreRed, scoreBlue])
    expect(next.scoreboard.history).toBeUndefined()
  })

  it('replaces the histogram payload while keeping prior history', () => {
    const seeded = applyMessage(
      initialScreenState,
      snapshot('scoreboard', {
        round_seq: 1,
        mode: 'fixed',
        scores: [scoreRed],
        history: [pointRed],
      }),
    )
    // Seq dedupe lives in connectRealtime; the reducer only merges what it is given.
    const next = applyMessage(
      seeded,
      event('scoreboard', {
        round_seq: 2,
        mode: 'split',
        scores: [{ ...scoreRed, live_total: 1300 }],
      }),
    )
    expect(next.scoreboard.mode).toBe('split')
    expect(next.scoreboard.round_seq).toBe(2)
    expect(next.history.map((point) => point.round_seq)).toEqual([1, 2])
  })

  it('keeps one history point per team when several events share a round', () => {
    const seeded = applyMessage(
      initialScreenState,
      snapshot('scoreboard', {
        round_seq: 1,
        mode: 'fixed',
        scores: [scoreRed, scoreBlue],
        history: [pointRed, pointBlue],
      }),
    )
    const firstEvent = applyMessage(
      seeded,
      event('scoreboard', { round_seq: 2, mode: 'fixed', scores: [scoreRed, scoreBlue] }, 3),
    )
    const secondEvent = applyMessage(
      firstEvent,
      event(
        'scoreboard',
        {
          round_seq: 2,
          mode: 'fixed',
          scores: [
            { ...scoreRed, live_total: 1250 },
            { ...scoreBlue, live_total: 950 },
          ],
        },
        4,
      ),
    )

    const roundTwo = secondEvent.history.filter((point) => point.round_seq === 2)
    expect(roundTwo).toEqual([
      { round_seq: 2, team_id: 10, cumulative_total: 1250 },
      { round_seq: 2, team_id: 20, cumulative_total: 950 },
    ])
    expect(secondEvent.history.filter((point) => point.round_seq === 1)).toEqual([
      pointRed,
      pointBlue,
    ])
  })

  it('keeps only the last 30 rounds of history on snapshot', () => {
    const longHistory: ScorePoint[] = []
    for (let round = 1; round <= 40; round += 1) {
      longHistory.push({ round_seq: round, team_id: 10, cumulative_total: round * 100 })
      longHistory.push({ round_seq: round, team_id: 20, cumulative_total: round * 90 })
    }
    const state = applyMessage(
      initialScreenState,
      snapshot('scoreboard', {
        round_seq: 40,
        mode: 'fixed',
        scores: [scoreRed, scoreBlue],
        history: longHistory,
      }),
    )

    expect(state.history).toHaveLength(60)
    expect(state.history[0]!.round_seq).toBe(11)
    expect(state.history[state.history.length - 1]!.round_seq).toBe(40)
  })

  it('normalizes a snapshot without scores to an empty array', () => {
    const state = applyMessage(
      initialScreenState,
      snapshot('scoreboard', { round_seq: 3, mode: 'fixed' }),
    )
    expect(state.scoreboard.scores).toEqual([])
    expect(state.scoreboard.round_seq).toBe(3)
  })

  it('leaves state untouched for error frames', () => {
    const seeded = applyMessage(
      initialScreenState,
      snapshot('scoreboard', {
        round_seq: 1,
        mode: 'fixed',
        scores: [scoreRed],
        history: [pointRed],
      }),
    )
    const errored = applyMessage(seeded, {
      type: 'error',
      topic: 'scoreboard',
      seq: 9,
      data: 'snapshot failed',
      at: '',
    })
    expect(errored).toBe(seeded)
  })
})

describe('applyMessage bulletin events', () => {
  it('honors deleted_id and updates in place without duplicates', () => {
    const seeded = applyMessage(
      initialScreenState,
      snapshot('bulletins', { bulletins: [bulletinNotice, bulletinInfo] }),
    )

    const deleted = applyMessage(seeded, event('bulletins', { deleted_id: bulletinInfo.id }))
    expect(deleted.bulletins).toEqual([bulletinNotice])

    const updated: BulletinRow = { ...bulletinNotice, title: '维护通知（更新）' }
    const merged = applyMessage(deleted, event('bulletins', { bulletins: [updated] }))
    expect(merged.bulletins).toEqual([updated])
  })

  it('prepends new bulletins', () => {
    const seeded = applyMessage(
      initialScreenState,
      snapshot('bulletins', { bulletins: [bulletinNotice] }),
    )
    const merged = applyMessage(seeded, event('bulletins', { bulletins: [bulletinInfo] }))
    expect(merged.bulletins.map((item) => item.id)).toEqual([bulletinInfo.id, bulletinNotice.id])
  })
})

describe('applyMessage gamebox events', () => {
  it('updates only the supplied gameboxes and checks', () => {
    const seeded = applyMessage(
      initialScreenState,
      snapshot('gameboxes', {
        gameboxes: [boxRed, boxBlue],
        checks: [checkRed, checkBlue],
      }),
    )
    const stoppedRed: GameboxState = { ...boxRed, status: 'stopped' }
    const downRed: CheckState = {
      gamebox_id: 1,
      status: 'down',
      checked_at: '2026-11-29T02:20:00Z',
    }
    const next = applyMessage(seeded, event('gameboxes', { gameboxes: [stoppedRed], checks: [downRed] }))

    expect(next.gameboxes[1]).toEqual(stoppedRed)
    expect(next.gameboxes[2]).toEqual(boxBlue)
    expect(next.checks[1]).toEqual(downRed)
    expect(next.checks[2]).toEqual(checkBlue)
  })
})

describe('applyMessage submission events', () => {
  it('prepends new submissions and dedupes by id', () => {
    const seeded = applyMessage(
      initialScreenState,
      snapshot('submissions', { submissions: [submissionOne, submissionTwo] }),
    )
    const merged = applyMessage(seeded, event('submissions', { submissions: [submissionTwo] }))
    expect(merged.submissions.map((row) => row.id)).toEqual([submissionTwo.id, submissionOne.id])
  })
})

describe('applyMessage round events', () => {
  it('replaces the round payload', () => {
    const next = applyMessage(
      initialScreenState,
      event('round', {
        event_status: 'running',
        round: {
          id: 4,
          seq: 2,
          status: 'running',
          started_at: '2026-11-29T02:00:00Z',
          ended_at: null,
          paused_at: null,
        },
      }),
    )
    expect(next.round.event_status).toBe('running')
    expect(next.round.round?.seq).toBe(2)
  })
})
