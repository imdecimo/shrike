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

export type TeamMember = { user_id: number; username: string; role: 'captain' | 'member' }
export type StaffMember = { user_id: number; username: string; role: 'admin' | 'referee' }

export type PreflightCheck = { name: string; ok: boolean; message: string; warning?: boolean }
export type PreflightReport = { ok: boolean; checks: PreflightCheck[] }
export type FieldError = { field: string; message: string; row?: number }
