import http from 'k6/http'
import ws from 'k6/ws'
import { check, sleep } from 'k6'
import { Trend } from 'k6/metrics'

const BASE = __ENV.BASE_URL || 'http://127.0.0.1:18080'
const SCALE = __ENV.SCALE || 'smoke'
// 拼错（如 SCALE=Full）时不能静默按 10 队跑：在 init 阶段直接报错退出。
if (SCALE !== 'smoke' && SCALE !== 'full') throw new Error(`SCALE must be smoke or full, got "${SCALE}"`)
const TEAMS = SCALE === 'full' ? 100 : 10
const ADMIN_PASSWORD = 'loadtest-admin-123'
const snapshotMs = new Trend('ws_snapshot_ms', true)

export const options = {
  // VU 的 cookie jar 默认每轮迭代重置，而 submit 只在首轮登录并缓存 CSRF；
  // 不关掉重置的话，第二轮起所有提交都会因为会话丢失变成 401。
  noCookiesReset: true,
  scenarios: {
    submit: { executor: 'constant-vus', exec: 'submit', vus: TEAMS, duration: '60s' },
    ws: { executor: 'constant-vus', exec: 'wsScenario', vus: 10, duration: '60s' },
  },
  thresholds: {
    'http_req_duration{scenario:submit,name:submit}': ['p(95)<200'],
    ws_snapshot_ms: ['p(95)<500'],
    'checks{check:rejected as not_found/duplicate/closed/limited}': ['rate>0.99'],
    'checks{check:first frame is snapshot}': ['rate>0.99'],
    'checks{check:ws connected}': ['rate>0.99'],
    'checks{check:team logged in}': ['rate>0.99'],
  },
}

function post(path, body, headers = {}) {
  return http.post(`${BASE}${path}`, JSON.stringify(body), {
    headers: { 'Content-Type': 'application/json', ...headers },
  })
}

function login(username, password, ip) {
  const headers = { 'X-Forwarded-For': ip }
  const res = post('/api/auth/login', { username, password }, headers)
  if (res.status !== 200) throw new Error(`login ${username}: ${res.status} ${res.body}`)
  const me = http.get(`${BASE}/api/auth/me`, { headers })
  return me.json('csrf_token')
}

function authed(method, path, csrf, body, ip = '127.0.0.1') {
  const params = { headers: { 'X-CSRF-Token': csrf, 'X-Forwarded-For': ip } }
  if (body !== undefined) {
    params.headers['Content-Type'] = 'application/json'
    return http.request(method, `${BASE}${path}`, JSON.stringify(body), params)
  }
  return http.request(method, `${BASE}${path}`, null, params)
}

// 朴素按逗号切分：依赖服务端生成的密码不含逗号（internal/team/team.go:38-47 的
// CredentialPassword 只产生 16 位十六进制）。
function credentialsFromCSV(raw) {
  const map = {}
  const lines = raw.trim().split('\n').slice(1)
  for (const line of lines) {
    const [username, password] = line.split(',')
    if (username && password) map[username] = password
  }
  return map
}

// 服务端只认 flag{32 位小写十六进制}，格式不符会在哈希查找之前直接 400
// （internal/flag/flag.go:118-130），所以压测 Flag 必须格式正确。
function missingFlag(teamIndex, iter) {
  const hex = ((teamIndex * 0x100000 + iter) >>> 0).toString(16).padStart(32, '0')
  return `flag{${hex}}`
}

export function setup() {
  const status = http.get(`${BASE}/api/setup/status`).json()
  if (status.needs_setup) {
    const setup = post('/api/setup', { token: 'e2e-bootstrap-token', username: 'root', password: ADMIN_PASSWORD })
    if (setup.status !== 201) throw new Error(`setup: ${setup.status}`)
  }
  const adminCSRF = login('root', ADMIN_PASSWORD, '127.0.0.1')
  const event = authed('POST', '/api/admin/events', adminCSRF, {
    name: `load-${SCALE}`,
    registration_mode: 'open_approval',
    round_duration_seconds: 1800,
    public_scoreboard: true,
  })
  if (event.status !== 201) throw new Error(`event: ${event.status} ${event.body}`)
  const eventID = event.json('id')
  const screenToken = event.json('screen_token')

  const target = authed('POST', `/api/admin/events/${eventID}/targets`, adminCSRF, {
    name: 'web',
    image: 'nginx:latest',
    internal_port: 80,
    flag_delivery: 'file',
    flag_file_path: '/flag',
    checker_type: 'builtin_http',
    // 真实解析器要求 {host}/{port} 占位符与显式 method（internal/target/checker.go:31），
    // 缺一项都会 400 invalid_target。
    checker_config: {
      url: 'http://{host}:{port}/',
      method: 'GET',
      expected_status: [200],
      timeout_ms: 1000,
    },
    attack_points: 50,
  })
  if (target.status !== 201) throw new Error(`target: ${target.status} ${target.body}`)

  const lines = ['team_name,affiliation,captain_username,member_usernames']
  for (let i = 0; i < TEAMS; i++) lines.push(`Team ${i},loadtest,team${i},`)
  const imported = http.post(`${BASE}/api/admin/events/${eventID}/teams/import`, lines.join('\n'), {
    headers: { 'Content-Type': 'text/csv', 'X-CSRF-Token': adminCSRF, 'X-Forwarded-For': '127.0.0.1' },
  })
  if (imported.status !== 201) throw new Error(`import: ${imported.status} ${imported.body}`)
  const credentials = credentialsFromCSV(imported.body)

  for (const action of ['preflight', 'ready', 'start']) {
    const res = authed('POST', `/api/admin/events/${eventID}/transition`, adminCSRF, { action })
    if (res.status !== 200) throw new Error(`${action}: ${res.status} ${res.body}`)
  }
  sleep(10)

  const teams = []
  for (let i = 0; i < TEAMS; i++) {
    const username = `team${i}`
    teams.push({
      username,
      password: credentials[username],
      // Per-VU X-Forwarded-For keeps the login rate limiter from collapsing all
      // 100 logins onto one IP; the load-test server must run TRUST_PROXY=true.
      ip: `10.0.${Math.floor(i / 250)}.${(i % 250) + 1}`,
    })
  }
  if (teams.some((t) => !t.password)) throw new Error('teams already exist (empty credentials); run against a fresh DB: TRUST_PROXY=true bash web/e2e/serve.sh')
  return { eventID, screenToken, teams }
}

let cachedCSRF = ''
let cachedUser = ''

export function submit(data) {
  const index = (__VU - 1) % data.teams.length
  const team = data.teams[index]
  let loggedIn = true
  if (cachedUser !== team.username) {
    try {
      cachedCSRF = login(team.username, team.password, team.ip)
      cachedUser = team.username
    } catch (e) {
      loggedIn = false
      console.error(e.message)
    }
  }
  // 每轮都产生一个样本：登录全挂时 check 率阈值会失败，而不是空过。
  check(loggedIn, { 'team logged in': (v) => v })
  if (!loggedIn) {
    sleep(6)
    return
  }
  const res = http.post(
    `${BASE}/api/submissions`,
    JSON.stringify({ flag: missingFlag(index, __ITER) }),
    {
      headers: {
        'Content-Type': 'application/json',
        'X-CSRF-Token': cachedCSRF,
        'X-Forwarded-For': team.ip,
      },
      // 阈值只统计提交请求本身：首轮每 VU 的 argon2 登录若混入会抬高 p95。
      tags: { name: 'submit' },
    },
  )
  let code = ''
  try {
    code = res.json('error.code') || ''
  } catch (e) {
    code = ''
  }
  check(res, {
    'rejected as not_found/duplicate/closed/limited': (r) =>
      [400, 409, 429].includes(r.status) && ['not_found', 'duplicate', 'closed', 'rate_limited'].includes(code),
  })
  sleep(6)
}

export function wsScenario(data) {
  const team = data.teams[(__VU - 1) % data.teams.length]
  const url = `${BASE.replace('http', 'ws')}/api/ws?event_id=${data.eventID}&topics=scoreboard&token=${data.screenToken}`
  const started = Date.now()
  // 大屏 token 的连接预算按“token+event+客户端 IP”计（internal/httpapi/ws.go:76-79），
  // 每个 VU 用独立 XFF，避免 10 路并发撞上 wsMaxScreenConnections=10。
  let gotFrame = false
  let res
  try {
    res = ws.connect(url, { headers: { 'X-Forwarded-For': team.ip } }, (socket) => {
      // 升级后没收到任何帧就关闭/超时：记一次超时样本并判失败，避免趋势为空时阈值空过。
      const recordMissingFrame = () => {
        if (gotFrame) return
        gotFrame = true
        snapshotMs.add(5000)
        check(false, { 'first frame is snapshot': (v) => v })
      }
      socket.on('message', (raw) => {
        if (gotFrame) return
        gotFrame = true
        let frame = null
        try {
          frame = JSON.parse(raw)
        } catch (e) {
          frame = null
        }
        // 订阅后的首帧必须是快照（internal/httpapi/ws.go:154-169）；error 帧不算数，
        // 也不计入延迟，避免把错误帧当成有效首帧。
        check(frame, { 'first frame is snapshot': (f) => f !== null && f.type === 'snapshot' })
        if (frame && frame.type === 'snapshot') snapshotMs.add(Date.now() - started)
        socket.close()
      })
      // 101 之后对端直接断开也会走这里；与超时路径共用 gotFrame 防止重复计数。
      socket.on('close', () => recordMissingFrame())
      socket.setTimeout(() => {
        recordMissingFrame()
        socket.close()
      }, 5000)
    })
  } catch (e) {
    // 连接直接抛异常（连回调都不执行）：同样留样本与失败检查，让检查率阈值失败，
    // 而不是把这些指标留空（k6 对空指标不判失败）。
    console.error(`ws connect: ${e.message}`)
    snapshotMs.add(5000)
    check(false, { 'first frame is snapshot': (v) => v })
    check(false, { 'ws connected': (r) => r && r.status === 101 })
    return
  }
  check(res, { 'ws connected': (r) => r && r.status === 101 })
  sleep(1)
}
