import { expect } from '@playwright/test'
import type { APIRequestContext } from '@playwright/test'

export const BASE = process.env.E2E_BASE_URL ?? 'http://127.0.0.1:18080'
const BOOTSTRAP_TOKEN = 'e2e-bootstrap-token'

export async function setupAdmin(request: APIRequestContext, username = 'root', password = 'e2e-password-123') {
  const res = await request.post(`${BASE}/api/setup`, {
    data: { token: BOOTSTRAP_TOKEN, username, password },
  })
  expect(res.status(), await res.text()).toBe(201)
}

export async function login(request: APIRequestContext, username: string, password: string) {
  const res = await request.post(`${BASE}/api/auth/login`, { data: { username, password } })
  expect(res.status(), await res.text()).toBe(200)
  const me = await request.get(`${BASE}/api/auth/me`)
  expect(me.status(), await me.text()).toBe(200)
  const body = (await me.json()) as { csrf_token: string }
  return { csrf: body.csrf_token }
}

type Method = 'GET' | 'POST' | 'PATCH' | 'DELETE'

export async function api(
  request: APIRequestContext,
  method: Method,
  path: string,
  csrf: string,
  data?: unknown,
) {
  const res = await request.fetch(`${BASE}/api${path}`, {
    method,
    headers: {
      'X-CSRF-Token': csrf,
      ...(data === undefined ? {} : { 'Content-Type': 'application/json' }),
    },
    data: data === undefined ? undefined : JSON.stringify(data),
  })
  return res
}

export async function createEvent(request: APIRequestContext, csrf: string) {
  const res = await api(request, 'POST', '/admin/events', csrf, {
    name: 'E2E CTF',
    registration_mode: 'open_approval',
    round_duration_seconds: 300,
    public_scoreboard: true,
  })
  expect(res.status(), await res.text()).toBe(201)
  return (await res.json()) as { id: number }
}

export async function createTarget(request: APIRequestContext, csrf: string, eventId: number) {
  const res = await api(request, 'POST', `/admin/events/${eventId}/targets`, csrf, {
    name: 'web',
    image: 'nginx:latest',
    internal_port: 80,
    flag_delivery: 'file',
    flag_file_path: '/flag',
    checker_type: 'builtin_http',
    checker_config: {
      url: 'http://{host}:{port}/',
      method: 'GET',
      expected_status: [200],
      timeout_ms: 1000,
    },
    attack_points: 50,
  })
  expect(res.status(), await res.text()).toBe(201)
}

export async function importTeams(request: APIRequestContext, csrf: string, eventId: number) {
  const csv = [
    'team_name,affiliation,captain_username,member_usernames',
    'Blue,ACME,blue-captain,',
    'Red,ACME,red-captain,',
  ].join('\n')
  const res = await request.fetch(`${BASE}/api/admin/events/${eventId}/teams/import`, {
    method: 'POST',
    headers: { 'Content-Type': 'text/csv', 'X-CSRF-Token': csrf },
    data: csv,
  })
  expect(res.status(), await res.text()).toBe(201)
  const text = await res.text()
  const [header, ...lines] = text.trim().split('\n')
  expect(header).toBe('username,password,team')
  const rows = lines.map((line) => line.split(','))
  const credentials = new Map<string, string>()
  for (const [username, password] of rows) {
    if (username && password) credentials.set(username, password)
  }
  if (credentials.size === 0) {
    throw new Error(`team import returned no credentials: ${text}`)
  }
  return credentials
}

export async function transition(request: APIRequestContext, csrf: string, eventId: number, action: string) {
  const res = await api(request, 'POST', `/admin/events/${eventId}/transition`, csrf, { action })
  expect(res.status(), await res.text()).toBe(200)
}

export async function seedReadyEvent(request: APIRequestContext, csrf: string) {
  const event = await createEvent(request, csrf)
  await createTarget(request, csrf, event.id)
  const credentials = await importTeams(request, csrf, event.id)
  await transition(request, csrf, event.id, 'preflight')
  await transition(request, csrf, event.id, 'ready')
  return { eventID: event.id, credentials }
}
