export type EventStatus =
  | 'draft' | 'preflight' | 'registration' | 'ready'
  | 'running' | 'paused' | 'finished' | 'archived'

export type EventAction =
  | 'preflight' | 'open_registration' | 'ready' | 'start'
  | 'pause' | 'resume' | 'finish' | 'archive' | 'revert_draft'

export type EventRules = {
  attack_points: number
  defense_points: number
  down_penalty: number
  attack_mode: 'fixed' | 'split'
  checker_retries: number
  checker_grace_seconds: number
  show_own_flag: boolean
  self_reset: 'off' | 'cooldown'
  max_team_size: number
  teardown_delay_seconds: number
}

export type Event = {
  id: number
  name: string
  description: string
  status: EventStatus
  registration_mode: 'closed' | 'invite' | 'open_approval'
  start_at: string | null
  end_at: string | null
  round_duration_seconds: number
  rules: EventRules
  flag_format: string
  public_scoreboard: boolean
  screen_token: string
  created_by: number | null
  created_at: string
  updated_at: string
}

export type Target = {
  id: number
  event_id: number
  name: string
  description: string
  image: string
  internal_port: number
  env: Record<string, string>
  flag_delivery: 'file' | 'checker' | 'none'
  flag_file_path: string
  checker_type: 'script' | 'builtin_http'
  checker_path: string
  checker_config: Record<string, unknown>
  cpu_limit: number
  memory_mb: number
  pids_limit: number
  attack_points: number
  defense_points: number | null
  enabled: boolean
  order_index: number
  ssh_enabled: boolean
  ssh_port: number | null
  ssh_user: string
  created_at: string
  updated_at: string
}

export type Team = {
  id: number
  event_id: number
  name: string
  affiliation: string
  invite_code: string
  status: 'pending' | 'approved' | 'rejected'
  member_count: number
  created_at: string
  updated_at: string
}

export type TeamMember = { user_id: number; username: string; role: 'captain' | 'member'; avatar_url?: string | null }
export type StaffMember = { user_id: number; username: string; role: 'admin' | 'referee' }

export type PreflightCheck = { name: string; ok: boolean; message: string; warning?: boolean }
export type PreflightReport = { ok: boolean; checks: PreflightCheck[] }
export type FieldError = { field: string; message: string; row?: number }

export type RealtimeTopic = 'scoreboard' | 'gameboxes' | 'submissions' | 'bulletins' | 'round'

export type ScoreRow = {
  team_id: number
  team_name: string
  live_attack: number
  live_total: number
  rank: number
}

export type ScorePoint = { round_seq: number; team_id: number; cumulative_total: number }

export type ScoreboardPayload = {
  round_seq: number
  mode: 'fixed' | 'split'
  scores: ScoreRow[]
  history?: ScorePoint[]
}

export type GameboxState = {
  id: number
  team_id: number
  team_name: string
  target_id: number
  target_name: string
  status: 'pending' | 'creating' | 'running' | 'stopped' | 'error' | 'removed'
}

export type CheckState = {
  gamebox_id: number
  status: 'ok' | 'mumble' | 'down' | 'error'
  checked_at: string
}

export type GameboxesPayload = { gameboxes?: GameboxState[]; checks?: CheckState[] }

export type SubmissionRow = {
  id: number
  round_seq: number
  submitter_team_id: number
  submitter_team_name: string
  victim_team_name: string
  target_name: string
  points: number
  created_at: string
}

export type SubmissionsPayload = { submissions?: SubmissionRow[] }

export type BulletinRow = {
  id: number
  title: string
  body: string
  severity: 'info' | 'warning' | 'critical'
  published_at: string
}

export type BulletinsPayload = { bulletins?: BulletinRow[]; deleted_id?: number }

export type RoundInfo = {
  id: number
  seq: number
  status: string
  started_at: string | null
  ended_at: string | null
  paused_at: string | null
}

export type RoundPayload = { event_status: EventStatus; round: RoundInfo | null }

export type ScreenEvent = {
  event_id: number
  name: string
  status: EventStatus
  round_duration_seconds: number
  topics: RealtimeTopic[]
}

export type RealtimeMessage = {
  type: 'snapshot' | 'event' | 'error'
  topic: RealtimeTopic
  seq: number
  data: unknown
  at: string
}

export type PlayerEvent = {
  id: number
  name: string
  description: string
  status: EventStatus
  registration_mode: 'closed' | 'invite' | 'open_approval'
  start_at: string | null
  end_at: string | null
  round_duration_seconds: number
  rules: EventRules
  flag_format: string
}

export type SSHInfo = {
  host: string
  port: number
  username: string
  password: string
}

export type MyGamebox = {
  id: number
  target_name: string
  host_port?: number
  status: string
  flag?: string
  ssh?: SSHInfo
}

export type MySubmission = {
  id: number
  round_seq: number
  target_name: string
  victim_team_name: string
  is_valid: boolean
  reason: string
  points: number
  created_at: string
}

export type SubmitResult = { accepted: boolean; points: number; round_seq: number }

export type BatchSubmissionResult = {
  accepted: boolean
  points: number
  round_seq: number
  code?: string
  message?: string
}

export type ResetResult = { gamebox_id: number; host_port: number; port_changed: boolean }

export type GameboxView = {
  id: number
  event_id: number
  team_id: number
  team_name: string
  target_id: number
  target_name: string
  internal_port: number
  container_id?: string
  host_port?: number
  status: 'pending' | 'creating' | 'running' | 'stopped' | 'error' | 'removed'
  last_error?: string
  created_at: string
  updated_at: string
  ssh?: SSHInfo
}

export type RoundView = {
  id: number
  event_id: number
  seq: number
  status: 'scheduled' | 'running' | 'settling' | 'settled' | 'aborted'
  planned_start_at: string
  started_at: string | null
  ended_at: string | null
  paused_at: string | null
}

export type AdjustmentView = {
  id: number
  event_id: number
  team_id: number
  round_id: number
  points: number
  reason: string
  created_by: number | null
  created_at: string
}

export type AdminBulletin = {
  id: number
  event_id: number
  title: string
  body: string
  severity: 'info' | 'warning' | 'critical'
  published_at: string | null
  created_at: string
  updated_at: string
}

export type Overview = {
  event_id: number
  event_status: EventStatus
  round: RoundInfo | null
  gameboxes: { pending: number; creating: number; running: number; stopped: number; error: number; removed: number; total: number }
  checks: { ok: number; mumble: number; down: number; error: number; total: number }
  submissions: { total: number; last_minute: number }
}

export type AuditEntry = {
  id: number
  actor_user_id: number | null
  actor_username: string
  event_id: number | null
  action: string
  target_type: string
  target_id: string
  detail: Record<string, unknown> | null
  ip: string
  created_at: string
}

export type AlertView = {
  id: number
  event_id: number
  rule: 'shared_flag' | 'volume_spike' | 'ip_cluster'
  severity: 'info' | 'warning' | 'critical'
  subject: string
  detail: Record<string, unknown>
  created_at: string
}

export type AdminUser = {
  id: number
  username: string
  role: 'user' | 'platform_admin'
  disabled: boolean
  avatar_url?: string | null
  created_at: string
}
