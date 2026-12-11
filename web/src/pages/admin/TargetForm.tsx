import { zodResolver } from '@hookform/resolvers/zod'
import { useForm, useWatch } from 'react-hook-form'
import { z } from 'zod'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Select } from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import type { Target } from '@/lib/types'

const DEFAULT_IMAGE = 'ubuntu:24.04'
const DEFAULT_FLAG_FILE_PATH = '/flag'
const BUILTIN_HTTP_HINT =
  '内置 HTTP 示例：{"url":"http://{host}:{port}/health","method":"GET","expected_status":[200],"timeout_ms":5000}；URL 必须包含 {host} 与 {port} 占位符。'

export type TargetFormPayload = {
  name: string
  image: string
  internal_port: number
  env: Record<string, string>
  flag_delivery: Target['flag_delivery']
  flag_file_path: string
  checker_type: Target['checker_type']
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
}

type TargetFormProps = {
  initial?: Target
  submitLabel?: string
  submitting?: boolean
  onSubmit: (payload: TargetFormPayload) => void | Promise<void>
}

function integerField(label: string, min: number, max: number) {
  const message = `${label}需在 ${min}–${max} 之间`
  return z
    .coerce.number({ message: '请输入数字' })
    .int('请输入整数')
    .min(min, message)
    .max(max, message)
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function parseJSONText(raw: string): { ok: true; value: unknown } | { ok: false } {
  try {
    return { ok: true, value: JSON.parse(raw) }
  } catch {
    return { ok: false }
  }
}

const schema = z
  .object({
    name: z.string().trim().min(1, '名称不能为空').max(64, '名称不能超过 64 个字符'),
    image: z.string().trim().min(1, '镜像不能为空').max(255, '镜像不能超过 255 个字符'),
    internal_port: integerField('内部端口', 1, 65535),
    env: z.string(),
    flag_delivery: z.enum(['file', 'checker', 'none'], {
      message: 'Flag 投放方式不合法',
    }),
    flag_file_path: z.string(),
    checker_type: z.enum(['script', 'builtin_http'], { message: 'Checker 类型不合法' }),
    checker_path: z.string(),
    checker_config: z.string(),
    cpu_limit: z
      .coerce.number({ message: '请输入数字' })
      .min(0.1, 'CPU 限制需在 0.1–8 之间')
      .max(8, 'CPU 限制需在 0.1–8 之间'),
    memory_mb: integerField('内存', 64, 8192),
    pids_limit: integerField('进程数', 16, 4096),
    attack_points: integerField('攻击分', 0, 1000),
    defense_points: z.string(),
    enabled: z.boolean(),
    order_index: integerField('排序值', 0, 2147483647),
    ssh_enabled: z.boolean(),
    // SSH fields are only validated while SSH is enabled; see superRefine.
    ssh_port: z.preprocess(
      (value) => (typeof value === 'number' && Number.isFinite(value) ? value : null),
      z.number().nullable(),
    ),
    ssh_user: z.string(),
  })
  .superRefine((values, ctx) => {
    const addIssue = (path: (string | number)[], message: string) => {
      ctx.addIssue({ code: 'custom', path, message })
    }

    const envText = values.env.trim()
    if (envText !== '') {
      const parsed = parseJSONText(envText)
      if (!parsed.ok) {
        addIssue(['env'], '环境变量必须是合法 JSON')
      } else if (!isPlainObject(parsed.value)) {
        addIssue(['env'], '环境变量必须是 JSON 对象')
      } else if (Object.values(parsed.value).some((value) => typeof value !== 'string')) {
        addIssue(['env'], '环境变量必须是字符串键值对')
      }
    }

    const configText = values.checker_config.trim()
    if (configText !== '') {
      const parsed = parseJSONText(configText)
      if (!parsed.ok) {
        addIssue(['checker_config'], 'Checker 配置必须是合法 JSON')
      } else if (!isPlainObject(parsed.value)) {
        addIssue(['checker_config'], 'Checker 配置必须是 JSON 对象')
      }
    }

    if (values.flag_delivery === 'file' && !values.flag_file_path.trim().startsWith('/')) {
      addIssue(['flag_file_path'], 'Flag 文件路径必须是容器内绝对路径')
    }

    if (values.flag_delivery === 'checker' && values.checker_type !== 'script') {
      addIssue(['checker_type'], 'Flag 由 Checker 判定时 Checker 必须是脚本')
    }

    if (values.ssh_enabled) {
      const sshPort = values.ssh_port ?? 22
      if (!Number.isInteger(sshPort) || sshPort < 1 || sshPort > 65535) {
        addIssue(['ssh_port'], 'SSH 端口需在 1–65535 之间')
      } else if (sshPort === values.internal_port) {
        addIssue(['ssh_port'], 'SSH 端口不能与服务端口相同')
      }
      const sshUser = values.ssh_user.trim()
      if (sshUser.length < 1 || sshUser.length > 32 || /[\s:]/.test(sshUser)) {
        addIssue(['ssh_user'], 'SSH 用户需为 1–32 个非空白、非冒号字符')
      }
    }

    if (values.checker_type === 'script') {
      const checkerPath = values.checker_path.trim()
      if (checkerPath === '') {
        addIssue(['checker_path'], 'Checker 脚本路径不能为空')
      } else if (checkerPath.length > 255) {
        addIssue(['checker_path'], 'Checker 脚本路径不能超过 255 个字符')
      } else if (checkerPath.startsWith('/')) {
        addIssue(['checker_path'], 'Checker 脚本路径必须是相对 CHECKER_DIR 的路径')
      } else if (checkerPath.split('/').includes('..')) {
        addIssue(['checker_path'], 'Checker 脚本路径不能越出 CHECKER_DIR')
      }
    }

    const defensePoints = values.defense_points.trim()
    if (defensePoints !== '') {
      if (!/^\d+$/.test(defensePoints)) {
        addIssue(['defense_points'], '请输入整数')
      } else if (Number(defensePoints) > 1000) {
        addIssue(['defense_points'], '防守分需在 0–1000 之间')
      }
    }
  })

type FormValues = z.infer<typeof schema>
type FormInput = z.input<typeof schema>

function parseJSONObject<T>(raw: string): T {
  const text = raw.trim()
  return text ? (JSON.parse(text) as T) : ({} as T)
}

function initialValues(initial?: Target): FormValues {
  return {
    name: initial?.name ?? '',
    image: initial?.image ?? DEFAULT_IMAGE,
    internal_port: initial?.internal_port ?? 80,
    env: initial ? JSON.stringify(initial.env ?? {}, null, 2) : '{}',
    flag_delivery: initial?.flag_delivery ?? 'file',
    flag_file_path: initial?.flag_file_path ?? DEFAULT_FLAG_FILE_PATH,
    checker_type: initial?.checker_type ?? 'script',
    checker_path: initial?.checker_path ?? '',
    checker_config: initial ? JSON.stringify(initial.checker_config ?? {}, null, 2) : '{}',
    cpu_limit: initial?.cpu_limit ?? 1,
    memory_mb: initial?.memory_mb ?? 512,
    pids_limit: initial?.pids_limit ?? 256,
    attack_points: initial?.attack_points ?? 50,
    defense_points: initial?.defense_points != null ? String(initial.defense_points) : '',
    enabled: initial?.enabled ?? true,
    order_index: initial?.order_index ?? 0,
    ssh_enabled: initial?.ssh_enabled ?? false,
    ssh_port: initial?.ssh_port ?? 22,
    ssh_user: initial?.ssh_user ?? 'root',
  }
}

function FormError({ message }: { message?: string }) {
  if (!message) return null
  return <p className="text-xs text-red-400">{message}</p>
}

export function TargetForm({
  initial,
  submitLabel,
  submitting = false,
  onSubmit,
}: TargetFormProps) {
  const {
    register,
    handleSubmit,
    control,
    formState: { errors },
  } = useForm<FormInput, unknown, FormValues>({
    resolver: zodResolver(schema),
    defaultValues: initialValues(initial),
  })

  const flagDelivery = useWatch({ control, name: 'flag_delivery' })
  const checkerType = useWatch({ control, name: 'checker_type' })

  const submit = handleSubmit(async (values) => {
    const payload: TargetFormPayload = {
      name: values.name.trim(),
      image: values.image.trim(),
      internal_port: values.internal_port,
      env: parseJSONObject<Record<string, string>>(values.env),
      flag_delivery: values.flag_delivery,
      flag_file_path:
        values.flag_delivery === 'file' ? values.flag_file_path.trim() : '',
      checker_type: values.checker_type,
      checker_path: values.checker_type === 'script' ? values.checker_path.trim() : '',
      checker_config: parseJSONObject<Record<string, unknown>>(values.checker_config),
      cpu_limit: values.cpu_limit,
      memory_mb: values.memory_mb,
      pids_limit: values.pids_limit,
      attack_points: values.attack_points,
      defense_points:
        values.defense_points.trim() === '' ? null : Number(values.defense_points.trim()),
      enabled: values.enabled,
      order_index: values.order_index,
      ssh_enabled: values.ssh_enabled,
      ssh_port: values.ssh_enabled ? (values.ssh_port ?? 22) : null,
      ssh_user: values.ssh_user.trim(),
    }
    try {
      await onSubmit(payload)
    } catch {
      // 父组件负责展示提交错误。
    }
  })

  return (
    <form className="space-y-4" onSubmit={submit} noValidate>
      <div className="grid gap-4 sm:grid-cols-2">
        <div className="space-y-2">
          <Label htmlFor="target-name">靶机名称</Label>
          <Input
            id="target-name"
            aria-invalid={Boolean(errors.name)}
            {...register('name')}
          />
          <FormError message={errors.name?.message} />
        </div>

        <div className="space-y-2">
          <Label htmlFor="target-image">镜像</Label>
          <Input
            id="target-image"
            aria-invalid={Boolean(errors.image)}
            {...register('image')}
          />
          <FormError message={errors.image?.message} />
        </div>

        <div className="space-y-2">
          <Label htmlFor="target-internal-port">内部端口</Label>
          <Input
            id="target-internal-port"
            type="number"
            min={1}
            max={65535}
            aria-invalid={Boolean(errors.internal_port)}
            {...register('internal_port', { valueAsNumber: true })}
          />
          <FormError message={errors.internal_port?.message} />
        </div>

        <div className="space-y-2">
          <Label htmlFor="target-order-index">排序</Label>
          <Input
            id="target-order-index"
            type="number"
            min={0}
            aria-invalid={Boolean(errors.order_index)}
            {...register('order_index', { valueAsNumber: true })}
          />
          <FormError message={errors.order_index?.message} />
        </div>

        <div className="space-y-2 sm:col-span-2">
          <div className="flex items-center gap-2">
            <input
              id="target-ssh-enabled"
              type="checkbox"
              className="size-4 rounded border-white/20 bg-white/5 accent-cyan-400"
              {...register('ssh_enabled')}
            />
            <Label htmlFor="target-ssh-enabled">启用 SSH</Label>
          </div>
          <p className="text-xs text-slate-500">
            镜像必须读取 `SSH_USER` / `SSH_PASSWORD` / `SSH_PORT` 并启动 sshd，否则 SSH 不可用。
          </p>
          <p className="text-xs text-slate-500">
            AWD 防守题请使用「源码 + supervisor」镜像（PID 1 为 supervisor，选手可改 /app 并用 supervisorctl 重启服务）；
            单二进制或服务作为 PID 1 的镜像只能看不能修。参考 deploy/targets/awd-python 与 docs/target-image-contract.md。
          </p>
        </div>

        <div className="space-y-2">
          <Label htmlFor="target-ssh-user">SSH 用户</Label>
          <Input
            id="target-ssh-user"
            aria-invalid={Boolean(errors.ssh_user)}
            {...register('ssh_user')}
          />
          <FormError message={errors.ssh_user?.message} />
        </div>

        <div className="space-y-2">
          <Label htmlFor="target-ssh-port">SSH 端口</Label>
          <Input
            id="target-ssh-port"
            type="number"
            min={1}
            max={65535}
            aria-invalid={Boolean(errors.ssh_port)}
            {...register('ssh_port', {
              setValueAs: (value) => (value === '' || value == null ? null : Number(value)),
            })}
          />
          <FormError message={errors.ssh_port?.message} />
        </div>

        <div className="space-y-2 sm:col-span-2">
          <Label htmlFor="target-env">环境变量（JSON）</Label>
          <Textarea
            id="target-env"
            aria-invalid={Boolean(errors.env)}
            placeholder='{"APP_ENV": "prod"}'
            {...register('env')}
          />
          <FormError message={errors.env?.message} />
        </div>

        <div className="space-y-2">
          <Label htmlFor="target-flag-delivery">Flag 投放方式</Label>
          <Select
            id="target-flag-delivery"
            aria-invalid={Boolean(errors.flag_delivery)}
            {...register('flag_delivery')}
          >
            <option value="file">文件</option>
            <option value="checker">Checker 判定</option>
            <option value="none">不投放</option>
          </Select>
          <FormError message={errors.flag_delivery?.message} />
          {flagDelivery === 'checker' ? (
            <p className="text-xs text-slate-500">
              Flag 由 Checker 判定时，Checker 类型只能是脚本。
            </p>
          ) : null}
        </div>

        {flagDelivery === 'file' ? (
          <div className="space-y-2">
            <Label htmlFor="target-flag-file-path">Flag 文件路径</Label>
            <Input
              id="target-flag-file-path"
              aria-invalid={Boolean(errors.flag_file_path)}
              placeholder="/flag"
              {...register('flag_file_path')}
            />
            <FormError message={errors.flag_file_path?.message} />
          </div>
        ) : null}

        <div className="space-y-2">
          <Label htmlFor="target-checker-type">Checker 类型</Label>
          <Select
            id="target-checker-type"
            aria-invalid={Boolean(errors.checker_type)}
            {...register('checker_type')}
          >
            <option value="script">脚本</option>
            <option value="builtin_http">内置 HTTP</option>
          </Select>
          <FormError message={errors.checker_type?.message} />
        </div>

        {checkerType === 'script' ? (
          <div className="space-y-2">
            <Label htmlFor="target-checker-path">Checker 脚本路径</Label>
            <Input
              id="target-checker-path"
              aria-invalid={Boolean(errors.checker_path)}
              placeholder="web/check.sh"
              {...register('checker_path')}
            />
            <FormError message={errors.checker_path?.message} />
          </div>
        ) : null}

        <div className="space-y-2 sm:col-span-2">
          <Label htmlFor="target-checker-config">Checker 配置（JSON）</Label>
          <Textarea
            id="target-checker-config"
            aria-invalid={Boolean(errors.checker_config)}
            {...register('checker_config')}
          />
          <FormError message={errors.checker_config?.message} />
          {checkerType === 'builtin_http' ? (
            <p className="text-xs text-slate-500">{BUILTIN_HTTP_HINT}</p>
          ) : null}
        </div>

        <div className="space-y-2">
          <Label htmlFor="target-cpu-limit">CPU 限制</Label>
          <Input
            id="target-cpu-limit"
            type="number"
            step="0.1"
            min={0.1}
            max={8}
            aria-invalid={Boolean(errors.cpu_limit)}
            {...register('cpu_limit', { valueAsNumber: true })}
          />
          <FormError message={errors.cpu_limit?.message} />
        </div>

        <div className="space-y-2">
          <Label htmlFor="target-memory-mb">内存（MB）</Label>
          <Input
            id="target-memory-mb"
            type="number"
            min={64}
            max={8192}
            aria-invalid={Boolean(errors.memory_mb)}
            {...register('memory_mb', { valueAsNumber: true })}
          />
          <FormError message={errors.memory_mb?.message} />
        </div>

        <div className="space-y-2">
          <Label htmlFor="target-pids-limit">进程数上限</Label>
          <Input
            id="target-pids-limit"
            type="number"
            min={16}
            max={4096}
            aria-invalid={Boolean(errors.pids_limit)}
            {...register('pids_limit', { valueAsNumber: true })}
          />
          <FormError message={errors.pids_limit?.message} />
        </div>

        <div className="space-y-2">
          <Label htmlFor="target-attack-points">攻击分</Label>
          <Input
            id="target-attack-points"
            type="number"
            min={0}
            max={1000}
            aria-invalid={Boolean(errors.attack_points)}
            {...register('attack_points', { valueAsNumber: true })}
          />
          <FormError message={errors.attack_points?.message} />
        </div>

        <div className="space-y-2">
          <Label htmlFor="target-defense-points">防守分（留空继承赛事）</Label>
          <Input
            id="target-defense-points"
            type="number"
            min={0}
            max={1000}
            aria-invalid={Boolean(errors.defense_points)}
            {...register('defense_points')}
          />
          <FormError message={errors.defense_points?.message} />
        </div>

        <div className="flex items-center gap-2 sm:col-span-2">
          <input
            id="target-enabled"
            type="checkbox"
            className="size-4 rounded border-white/20 bg-white/5 accent-cyan-400"
            {...register('enabled')}
          />
          <Label htmlFor="target-enabled">启用</Label>
        </div>
      </div>

      <Button type="submit" disabled={submitting}>
        {submitting ? '正在保存…' : (submitLabel ?? (initial ? '保存修改' : '添加靶机'))}
      </Button>
    </form>
  )
}
