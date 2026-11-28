import { zodResolver } from '@hookform/resolvers/zod'
import { useForm } from 'react-hook-form'
import { z } from 'zod'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Select } from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import type { Event, EventRules } from '@/lib/types'

const defaultRules: EventRules = {
  attack_points: 50,
  defense_points: 30,
  down_penalty: 0,
  attack_mode: 'fixed',
  checker_retries: 2,
  checker_grace_seconds: 30,
  show_own_flag: true,
  self_reset: 'off',
  max_team_size: 4,
  teardown_delay_seconds: 600,
}

export type EventFormPayload = {
  name: string
  description: string
  registration_mode: Event['registration_mode']
  start_at: string
  end_at: string
  round_duration_seconds: number
  rules: EventRules
  flag_format: string
  public_scoreboard: boolean
}

type EventFormProps = {
  initial?: Event
  submitLabel?: string
  submitting?: boolean
  onSubmit: (payload: EventFormPayload) => void | Promise<void>
}

function toDatetimeLocal(iso: string | null | undefined): string {
  if (!iso) return ''
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return ''
  const pad = (value: number) => String(value).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
}

function toRFC3339(value: string): string {
  if (!value) return ''
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return ''
  return date.toISOString()
}

function resolveRules(rules: Partial<EventRules> | undefined): EventRules {
  return { ...defaultRules, ...rules }
}

const schema = z
  .object({
    name: z.string().trim().min(1, '赛事名称不能为空').max(64, '赛事名称不能超过 64 个字符'),
    description: z.string().max(2000, '赛事描述不能超过 2000 个字符'),
    registration_mode: z.enum(['closed', 'invite', 'open_approval'], {
      message: '报名模式不合法',
    }),
    start_at: z.string(),
    end_at: z.string(),
    round_duration_seconds: z
      .number({ message: '请输入数字' })
      .int('请输入整数')
      .min(60, '回合时长需在 60–1800 秒之间')
      .max(1800, '回合时长需在 60–1800 秒之间'),
    flag_format: z.string().trim().min(1, 'Flag 格式不能为空').max(32, 'Flag 格式不能超过 32 个字符'),
    public_scoreboard: z.boolean(),
    attack_points: z
      .number({ message: '请输入数字' })
      .int('请输入整数')
      .min(0, '攻击分值需在 0–1000 之间')
      .max(1000, '攻击分值需在 0–1000 之间'),
    defense_points: z
      .number({ message: '请输入数字' })
      .int('请输入整数')
      .min(0, '防守分值需在 0–1000 之间')
      .max(1000, '防守分值需在 0–1000 之间'),
    max_team_size: z
      .number({ message: '请输入数字' })
      .int('请输入整数')
      .min(1, '队伍人数上限需在 1–10 之间')
      .max(10, '队伍人数上限需在 1–10 之间'),
  })
  .refine(
    (values) => {
      if (!values.start_at || !values.end_at) return true
      return new Date(values.end_at).getTime() > new Date(values.start_at).getTime()
    },
    { message: '结束时间必须晚于开始时间', path: ['end_at'] },
  )

type FormValues = z.infer<typeof schema>

function FormError({ message }: { message?: string }) {
  if (!message) return null
  return <p className="text-xs text-red-400">{message}</p>
}

export function EventForm({
  initial,
  submitLabel,
  submitting = false,
  onSubmit,
}: EventFormProps) {
  const rules = resolveRules(initial?.rules)
  const {
    register,
    handleSubmit,
    formState: { errors },
  } = useForm<FormValues>({
    resolver: zodResolver(schema),
    defaultValues: {
      name: initial?.name ?? '',
      description: initial?.description ?? '',
      registration_mode: initial?.registration_mode ?? 'closed',
      start_at: toDatetimeLocal(initial?.start_at),
      end_at: toDatetimeLocal(initial?.end_at),
      round_duration_seconds: initial?.round_duration_seconds ?? 300,
      flag_format: initial?.flag_format ?? 'flag',
      public_scoreboard: initial?.public_scoreboard ?? true,
      attack_points: rules.attack_points,
      defense_points: rules.defense_points,
      max_team_size: rules.max_team_size,
    },
  })

  const submit = handleSubmit(async (values) => {
    const payload: EventFormPayload = {
      name: values.name.trim(),
      description: values.description,
      registration_mode: values.registration_mode,
      start_at: toRFC3339(values.start_at),
      end_at: toRFC3339(values.end_at),
      round_duration_seconds: values.round_duration_seconds,
      rules: {
        ...rules,
        attack_points: values.attack_points,
        defense_points: values.defense_points,
        max_team_size: values.max_team_size,
      },
      flag_format: values.flag_format.trim(),
      public_scoreboard: values.public_scoreboard,
    }
    try {
      await onSubmit(payload)
    } catch {
      // 父页面负责展示提交错误。
    }
  })

  return (
    <form className="space-y-4" onSubmit={submit} noValidate>
      <div className="grid gap-4 sm:grid-cols-2">
        <div className="space-y-2 sm:col-span-2">
          <Label htmlFor="event-name">赛事名称</Label>
          <Input
            id="event-name"
            aria-invalid={Boolean(errors.name)}
            {...register('name')}
          />
          <FormError message={errors.name?.message} />
        </div>

        <div className="space-y-2 sm:col-span-2">
          <Label htmlFor="event-description">赛事描述</Label>
          <Textarea
            id="event-description"
            aria-invalid={Boolean(errors.description)}
            {...register('description')}
          />
          <FormError message={errors.description?.message} />
        </div>

        <div className="space-y-2">
          <Label htmlFor="event-registration-mode">报名模式</Label>
          <Select
            id="event-registration-mode"
            aria-invalid={Boolean(errors.registration_mode)}
            {...register('registration_mode')}
          >
            <option value="closed">关闭报名</option>
            <option value="invite">邀请制</option>
            <option value="open_approval">开放报名（审核）</option>
          </Select>
          <FormError message={errors.registration_mode?.message} />
        </div>

        <div className="space-y-2">
          <Label htmlFor="event-round-duration">回合时长（秒）</Label>
          <Input
            id="event-round-duration"
            type="number"
            min={60}
            max={1800}
            aria-invalid={Boolean(errors.round_duration_seconds)}
            {...register('round_duration_seconds', { valueAsNumber: true })}
          />
          <FormError message={errors.round_duration_seconds?.message} />
        </div>

        <div className="space-y-2">
          <Label htmlFor="event-start-at">开始时间</Label>
          <Input
            id="event-start-at"
            type="datetime-local"
            step="1"
            aria-invalid={Boolean(errors.start_at)}
            {...register('start_at')}
          />
          <FormError message={errors.start_at?.message} />
        </div>

        <div className="space-y-2">
          <Label htmlFor="event-end-at">结束时间</Label>
          <Input
            id="event-end-at"
            type="datetime-local"
            step="1"
            aria-invalid={Boolean(errors.end_at)}
            {...register('end_at')}
          />
          <FormError message={errors.end_at?.message} />
        </div>

        <div className="space-y-2">
          <Label htmlFor="event-flag-format">Flag 格式</Label>
          <Input
            id="event-flag-format"
            aria-invalid={Boolean(errors.flag_format)}
            {...register('flag_format')}
          />
          <FormError message={errors.flag_format?.message} />
        </div>

        <div className="space-y-2">
          <Label htmlFor="event-attack-points">攻击分值</Label>
          <Input
            id="event-attack-points"
            type="number"
            min={0}
            max={1000}
            aria-invalid={Boolean(errors.attack_points)}
            {...register('attack_points', { valueAsNumber: true })}
          />
          <FormError message={errors.attack_points?.message} />
        </div>

        <div className="space-y-2">
          <Label htmlFor="event-defense-points">防守分值</Label>
          <Input
            id="event-defense-points"
            type="number"
            min={0}
            max={1000}
            aria-invalid={Boolean(errors.defense_points)}
            {...register('defense_points', { valueAsNumber: true })}
          />
          <FormError message={errors.defense_points?.message} />
        </div>

        <div className="space-y-2">
          <Label htmlFor="event-max-team-size">队伍人数上限</Label>
          <Input
            id="event-max-team-size"
            type="number"
            min={1}
            max={10}
            aria-invalid={Boolean(errors.max_team_size)}
            {...register('max_team_size', { valueAsNumber: true })}
          />
          <FormError message={errors.max_team_size?.message} />
        </div>

        <div className="flex items-center gap-2 sm:col-span-2">
          <input
            id="event-public-scoreboard"
            type="checkbox"
            className="size-4 rounded border-white/20 bg-white/5 accent-cyan-400"
            {...register('public_scoreboard')}
          />
          <Label htmlFor="event-public-scoreboard">公开排行榜</Label>
        </div>
      </div>

      <Button type="submit" disabled={submitting}>
        {submitting ? '正在保存…' : (submitLabel ?? (initial ? '保存修改' : '创建赛事'))}
      </Button>
    </form>
  )
}
