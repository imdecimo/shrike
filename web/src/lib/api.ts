import type { FieldError, PreflightCheck } from './types'

let csrfToken = ''

export function setCSRFToken(token: string) {
  csrfToken = token
}

export class ApiError extends Error {
  readonly status: number
  readonly code: string
  readonly fields?: FieldError[]
  readonly checks?: PreflightCheck[]

  constructor(
    status: number,
    code: string,
    message: string,
    fields?: FieldError[],
    checks?: PreflightCheck[],
  ) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.fields = fields
    this.checks = checks
  }
}

type ErrorEnvelope = {
  error?: { code?: string; message?: string }
  fields?: unknown
  checks?: unknown
}

async function request(path: string, init: RequestInit = {}): Promise<Response> {
  const method = (init.method ?? 'GET').toUpperCase()
  const headers = new Headers(init.headers)
  if (init.body && !(init.body instanceof FormData) && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json')
  }
  if (!['GET', 'HEAD', 'OPTIONS'].includes(method) && csrfToken) {
    headers.set('X-CSRF-Token', csrfToken)
  }
  const res = await fetch(`/api${path}`, { ...init, headers, credentials: 'include' })
  if (!res.ok) {
    let code = 'http_error'
    let message = res.statusText || '请求失败'
    let fields: FieldError[] | undefined
    let checks: PreflightCheck[] | undefined
    try {
      const body = (await res.json()) as ErrorEnvelope | null
      code = body?.error?.code ?? code
      message = body?.error?.message ?? message
      if (Array.isArray(body?.fields)) {
        fields = body.fields as FieldError[]
      }
      if (Array.isArray(body?.checks)) {
        checks = body.checks as PreflightCheck[]
      }
    } catch {
      // 非 JSON 错误响应，保留状态文本。
    }
    throw new ApiError(res.status, code, message, fields, checks)
  }
  return res
}

export async function api<T>(path: string, init: RequestInit = {}): Promise<T> {
  const res = await request(path, init)
  if (res.status === 204) {
    return undefined as T
  }
  return (await res.json()) as T
}

export async function apiText(path: string, init: RequestInit = {}): Promise<string> {
  const res = await request(path, init)
  return res.text()
}
