# AWD Arena 设计规格

- 日期：2026-11-28
- 状态：待评审
- 工作名：`awd-arena`（可随时改名）
- 目标读者：实现者、赛事主办方

## 1. 背景与目标

Cardinal 是一套可用的 AWD 平台，但存在明显问题：启动即强制进入“创建比赛”流程，赛前配置不可反复修改，管理端和选手端界面陈旧，容器编排与赛事逻辑耦合较深，扩展困难。

本项目要做一个新的 AWD 赛事平台，满足：

- 平台启动即可用，赛事是可控的生命周期对象，草稿可反复修改，预检通过后一键开赛。
- 面向校内赛与公开赛事，单场赛事，数十到一百余支队伍。
- Web 端完成办赛全流程：靶机配置、队伍管理、回合运营、实时大屏、成绩导出。
- 现代、动画流畅、可读性强的 UI；选手端和管理端都要好用。
- 首版只做 AWD，架构为后续扩展赛制保留空间。
- 功能完整、可恢复：平台重启、容器崩溃、Checker 超时都不能导致重复计分或数据不一致。

## 2. 范围

### 2.1 做

- 赛事生命周期与开赛向导、预检。
- 队伍注册/邀请/审核、批量导入、成员管理。
- 靶机（Target）配置与平台全托管的 Docker 容器（GameBox）。
- 回合引擎、Flag 轮换与注入、Checker 调度、计分、排行榜快照。
- Flag 提交、反作弊校验与限流。
- 实时 WebSocket、选手端、管理端、只读大屏。
- 审计日志、成绩导出、备份脚本、`platform doctor` 自检。
- 单机 Docker Compose 部署。

### 2.2 不做（v1）

- 多宿主机 / K8s / Agent 编排（保留 `Orchestrator` 接口）。
- Jeopardy、理论答题等多赛制。
- 多租户 SaaS、多场赛事并行。
- 选手攻击机（Attack Box）、队伍 VPN、靶机内网隔离策略。
- 在线镜像上传（使用外部 Registry 或宿主机已有镜像）。
- Checker 沙箱（容器级隔离）；v1 用受限子进程 + 超时。
- 国际化（UI 中文优先，文案集中管理以便后续抽取）。

## 3. 角色

| 角色 | 说明 | 权限要点 |
|---|---|---|
| 平台管理员 | 部署级管理员 | 所有赛事、平台设置、用户管理 |
| 赛事管理员 | 单场赛事负责人 | 本赛事配置、队伍、靶机、开赛、公告 |
| 裁判 | 运维/裁判 | 监控、暂停/恢复、重置、手动加减分、重算回合 |
| 队长 | 队伍负责人 | 管理本队成员、提交 Flag、查看本队数据 |
| 队员 | 队伍成员 | 提交 Flag、查看本队数据 |
| 观众 | 未登录或只读 | 公开排行榜、公告、大屏（凭 token） |

实现上使用全局角色（`platform_admin` / `user`）+ 赛事级成员（`event_staff.role`）+ 队伍成员关系做三重校验。任何 API 都必须同时检查资源归属，禁止只靠前端隐藏。

## 4. 赛事生命周期

```
draft → preflight → registration(可选) → ready → running ⇄ paused → finished → archived
```

- `draft`：可任意修改配置，可删除；不产生回合。
- `preflight`：执行预检（镜像可拉取、端口可用、Checker 冒烟、资源估算），失败可修复后重试。
- `registration`：可选阶段；根据报名策略接收队伍，管理员审批。
- `ready`：阵容与配置冻结，可随时开赛。
- `running`：回合引擎运行，接受提交。
- `paused`：回合计时冻结，提交拒绝，容器保持运行，Checker 停止。
- `finished`：只读，保留最终快照与大屏；容器在宽限期后停止。
- `archived`：容器与端口释放，数据保留可导出；不可回到 running。

关键规则：

- 平台启动后进入管理控制台空状态，不强制创建赛事。
- 只有 `running` 才接受 Flag 提交、产生新回合。
- `draft` / `preflight` / `ready` 的修改不触发任何计分副作用。
- `start_at` / `end_at` 仅用于展示与排期参考；开赛、暂停、结束必须由管理员显式触发，v1 不做自动开赛。
- 状态切换写审计日志；非法跃迁由服务端状态机拒绝。

### 4.1 开赛向导

1. 基本信息：名称、时间、回合时长、报名策略。
2. 靶机：镜像、内部端口、环境变量、Flag 交付方式、Checker、资源限制、分值。
3. 队伍：CSV 导入或报名审批；缺失的账号自动创建并生成随机初始密码，结果以一次性凭据文件导出；已存在账号按用户名复用。
4. 计分规则：攻击分、防守分、宕机扣分、攻击分模式、是否展示己方 Flag、自助重置策略。
5. 预检与开赛：逐项检查并给出可操作错误；通过后一键开赛。

## 5. 总体架构

```
浏览器 (React SPA)
   │  REST + WebSocket
   ▼
Go 平台进程 (单实例)
   ├─ httpapi / auth / rbac
   ├─ event / team / target
   ├─ gamebox  ── Docker Engine API ──► 靶机容器
   ├─ checker  ── 受限子进程 ──► /checkers 下的脚本
   ├─ round / scoring / scoreboard
   ├─ realtime (WS hub)
   ├─ worker (Postgres 队列, SKIP LOCKED)
   └─ store (sqlc + pgx)
   │
   ▼
PostgreSQL 16
```

- 单平台实例，无 Redis、无外部消息队列。
- 后台任务持久化在 `jobs` 表，进程重启后继续执行。
- 前端构建产物通过 `go:embed` 进入二进制；生产由 Go 直接提供静态资源，开发期 Vite 代理。
- 所有时间以 UTC 存库，展示时按实例配置的时区（默认 `Asia/Shanghai`）渲染。

## 6. 模块划分与接口

```
cmd/server/                启动、依赖装配
internal/
  config/                  环境变量、默认值、校验
  httpapi/                 路由、请求校验、RBAC 中间件、限流
  auth/                    密码、会话、登录限流
  event/                   状态机、生命周期动作
  team/                    队伍、成员、导入、审核
  target/                  靶机配置与校验
  gamebox/                 Orchestrator 接口 + Docker 实现 + 对账
  checker/                 Checker 运行器、内置 HTTP Checker、协议适配
  round/                   回合调度、Flag 轮换、结算
  scoring/                 纯函数计分规则
  scoreboard/              快照、排名、历史
  realtime/                WS hub、主题订阅、事件序号
  flag/                    生成、加密、哈希、注入
  store/                   sqlc 生成代码、事务、迁移
  worker/                  任务队列与 worker 池
  audit/                   审计日志
web/                       React SPA
deploy/                    compose、Caddy、备份脚本
```

关键接口（Go）：

```go
type Orchestrator interface {
    Create(ctx context.Context, spec GameBoxSpec) (GameBoxHandle, error)
    Reset(ctx context.Context, handle GameBoxHandle) (GameBoxHandle, error)
    Stop(ctx context.Context, handle GameBoxHandle) error
    Remove(ctx context.Context, handle GameBoxHandle) error
    Inspect(ctx context.Context, handle GameBoxHandle) (GameBoxState, error)
}

type Checker interface {
    Check(ctx context.Context, in CheckInput) CheckResult   // 可用性 + Flag 正确性
    Put(ctx context.Context, in PutInput) error             // 注入新 Flag（可选）
}

type ScoreRule interface {
    Settle(round RoundData) []TeamDelta
}
```

- `Orchestrator` 的 Docker 实现之外，测试提供 `fake` 实现，E2E 使用。
- Checker 运行器不依赖具体实现，脚本与内置 HTTP 都实现 `Checker`。
- 计分函数无副作用，便于单测与重算。

## 7. 数据模型

PostgreSQL，`golang-migrate` 管理迁移。所有表含 `created_at` / `updated_at`（按需）。

| 表 | 关键字段 |
|---|---|
| `users` | `id`, `username` (citext unique), `password_hash`, `global_role`, `disabled`, `last_login_at` |
| `teams` | `id`, `event_id`, `name`, `logo_path`, `affiliation`, `invite_code`, `status` (pending/approved/rejected), unique(event_id,name) |
| `team_members` | `team_id`, `user_id`, `role` (captain/member), `event_id`, unique(event_id,user_id) |
| `events` | `id`, `name`, `status`, `description`, `registration_mode`, `start_at`, `end_at`, `round_duration_seconds`, `rules` (jsonb), `flag_format`, `public_scoreboard`, `screen_token`, `created_by` |
| `event_staff` | `event_id`, `user_id`, `role` (admin/referee), unique(event_id,user_id) |
| `targets` | `id`, `event_id`, `name`, `description`, `image`, `internal_port`, `env` (jsonb), `flag_delivery` (file/checker/none), `flag_file_path`, `checker_type` (script/builtin_http), `checker_config` (jsonb), `checker_path`, `cpu_limit`, `memory_mb`, `pids_limit`, `attack_points`, `defense_points` (null 继承赛事), `enabled`, `order_index` |
| `gameboxes` | `id`, `event_id`, `team_id`, `target_id`, `container_id`, `host_port`, `status`, `current_flag_ciphertext`, `current_flag_hash`, `current_flag_round`, `last_error`, unique(event_id,team_id,target_id) |
| `rounds` | `id`, `event_id`, `seq`, `status` (scheduled/running/settling/settled/aborted), `planned_start_at`, `started_at`, `ended_at`, `paused_at`, unique(event_id,seq) |
| `check_results` | `id`, `round_id`, `gamebox_id`, `status` (ok/mumble/down/error), `message`, `latency_ms`, `attempt`, `checked_at` |
| `flag_submissions` | `id`, `event_id`, `round_id`, `submitter_team_id`, `victim_gamebox_id`, `flag_hash`, `is_valid`, `reason`, `points`, `created_at`；部分唯一索引 (round_id, submitter_team_id, victim_gamebox_id) WHERE is_valid |
| `score_snapshots` | `round_id`, `team_id`, `attack_points`, `defense_points`, `adjustment_points`, `round_total`, `cumulative_total`, `rank`, `last_score_at`, PK(round_id,team_id) |
| `score_adjustments` | `id`, `event_id`, `team_id`, `round_id`（非空，指定生效回合）, `points`, `reason`, `created_by` |
| `bulletins` | `id`, `event_id`, `title`, `body`, `severity`, `published_at`, `created_by` |
| `audit_logs` | `id`, `actor_user_id`, `event_id`, `action`, `target_type`, `target_id`, `detail` (jsonb), `ip`, `created_at` |
| `jobs` | `id`, `kind`, `payload` (jsonb), `run_at`, `status`, `attempts`, `locked_by`, `locked_at`, `last_error` |
| `port_allocations` | `port`, `event_id`, `gamebox_id`（分配后可空，删除实例时释放）, unique(port) |
| `sessions` | `id` (token 哈希), `user_id`, `expires_at`, `ip`, `user_agent` |
| `settings` | `key`, `value` (jsonb) |

约定：

- 队伍按赛事隔离（`teams.event_id`），同一账号可参加多场赛事。
- Flag 明文只以 AES-256-GCM 密文保存；同时保存 SHA-256 哈希用于提交匹配。密钥由 `SECRET_KEY` 经 HKDF 派生，支持密钥轮换脚本。
- 提交记录只存哈希；任何 API 不返回其他队伍的 Flag。
- `rules` 默认值：`attack_points=50`, `defense_points=30`, `down_penalty=0`, `attack_mode=fixed`, `checker_retries=2`, `checker_grace_seconds=30`, `show_own_flag=true`, `self_reset=off`, `max_team_size=4`, `teardown_delay_seconds=600`。

## 8. AWD 运行机制

### 8.1 靶机与容器

- 每个 `target` 是一个镜像 + 内部端口；每个 `(team, target)` 对应一个 `gamebox` 容器。
- 容器 label：`awd.event`, `awd.team`, `awd.target`, `awd.gamebox`，用于重启对账。
- 资源限制默认：CPU 1 核、内存 512MB、PID 256；每场赛事的靶机独立 bridge 网络 `awd-evt-<id>`。
- 端口从平台端口池（`PORT_RANGE_START`..`PORT_RANGE_END`）事务性分配并持久化；重置优先复用原端口，冲突时重新分配并提示。
- 容器安全：非特权、drop all capabilities、禁止挂载 docker.sock、不允许 `--privileged`、不使用 host 网络。
- 容器退出**不自动重启**。被攻击打挂导致的宕机延续到裁判重置为止，这是 AWD 的博弈前提。
- 平台重启只做对账：核对容器 ID、状态、端口与 DB；不重启已退出容器，不重建丢失容器（标记 error 并告警），除非管理员显式触发“修复”。
- 比赛结束或归档：`finished` 后延迟 `teardown_delay`（默认 10 分钟）停止容器；`archived` 删除容器与端口分配。

### 8.2 回合时间线

默认回合时长 300 秒，可在 60–1800 秒之间配置。

```
t=0
  ├─ 为每个 gamebox 生成新 Flag 并注入
  │    file: 通过 Docker API 写入容器内 flag_file_path
  │    checker: 调用 Checker.Put
  │    none: 仅记录（不推荐，预检警告）
  ├─ 提交窗口开启
  └─ 为每个 gamebox 调度 Checker.Check（内部重试 checker_retries 次，间隔 grace/retries）
t=D
  ├─ 提交窗口关闭
  ├─ 等待未完成的检查，最多 settle_timeout（默认 60s）
  ├─ 结算：攻击分 + 防守分 + 手动调整 → score_snapshots
  ├─ 广播回合结果
  └─ 调度下一回合
```

- 回合开始与结束由 `round.start` / `round.settle` 任务驱动，任务幂等。
- 暂停立即生效：记录 `paused_at`，拒绝提交、停止调度新检查，已发出的检查允许完成并保留结果；恢复时按剩余时长顺延 `ended_at`，继续当前回合。暂停不停止容器。
- 每个回合对每个 gamebox 只有一个 SLA 结论（内部重试只用于排除偶发抖动）。
- 检查未在 `settle_timeout` 内完成：该实例按 DOWN 计，Checker 侧记 `error` 并告警。
- 管理员可“重算回合”：在事务内删除该回合快照与对应攻击分，按提交记录与检查结果确定性重建；操作写审计。仅允许在暂停或结束后执行。

### 8.3 Flag

- 格式：`flag{<32 位小写十六进制>}`，前缀可配。
- 每次注入生成新随机值，长度固定 32 hex，杜绝可预测性。Flag 生成、密文/哈希入库与回合标记在同一数据库事务内完成；容器注入在事务提交后异步执行，失败时该实例标记 `error` 并告警。
- 队内可见性：`show_own_flag=true` 时选手端展示本队当前 Flag（方便自测）；关闭后只能从靶机内获取。永远不展示他队 Flag。
- 提交规范化：去除首尾空白，不忽略大小写；格式不符直接拒绝且计入限流。

### 8.4 提交与校验

按顺序校验：

1. 赛事处于 `running`，当前回合提交窗口开启。
2. 队伍已批准且在赛事中。
3. Flag 格式正确，限流通过（默认 10 次/分钟/队）。
4. 命中当前回合某个 gamebox 的 `current_flag_hash`。
5. 命中实例不属于提交队伍（禁止自提交）。
6. 该队伍本回合未提交过同一 Flag（唯一索引兜底）。

通过：写 `flag_submissions`，即时累加临时榜攻击分并广播 `attack.flag` 事件；正式分在结算时写入快照。
拒绝：记录原因（`invalid_format` / `not_found` / `self` / `duplicate` / `closed` / `rate_limited`），不返回 Flag 归属等敏感信息给提交者；审计与反作弊告警在管理端可见。

反作弊告警（只告警不自动判罚）：

- 同一 Flag 在 10 秒内被 3 支以上队伍提交。
- 某队伍提交量异常（超过均值 + 3σ）。
- 提交来源 IP 异常聚集（同一 IP 多队登录/提交）。

### 8.5 计分

- 攻击：每个有效 Flag 得该靶机 `attack_points`；`split` 模式下按该 Flag 的有效提交队伍数均分（向下取整，余数归首个提交）。
- 防守：SLA `ok` → `defense_points`；`mumble` / `down` → 0；`down_penalty > 0` 时额外扣分。
- 手动调整：裁判可加/减分，必须填原因，计入 `adjustment_points`。调整必须指定生效回合（默认当前回合；赛事结束后可选最后回合）；若该回合已结算，必须重算该回合才计入累计。
- 总分 = 攻击 + 防守 + 调整，跨回合累计。
- 排名：`cumulative_total` 降序，同分按“最后一次得分时间”升序；仍同分按队伍创建时间。
- 实时榜：回合内展示临时分（已结算累计 + 当前有效攻击分），标注“临时”；结算后以快照为准。`split` 模式下临时榜按当前有效提交队数预估，结算时以最终队数为准。

## 9. Checker 协议 v1

### 9.1 脚本 Checker

- 位置：宿主机 `CHECKER_DIR`（默认 `./checkers`），以只读方式挂载到平台容器 `/checkers`；管理员在 UI 中选择文件名。
- 调用：直接 exec 文件（不经 shell），参数为子命令。
- 环境变量（仅白名单）：

```
AWD_HOST         靶机地址（PUBLIC_HOST）
AWD_PORT         靶机映射端口
AWD_TEAM_ID      队伍 ID
AWD_TEAM_NAME    队伍名
AWD_TARGET       靶机名
AWD_ROUND        回合序号
AWD_FLAG         当前 Flag（check/put 时提供）
AWD_TIMEOUT_MS   超时毫秒数
```

- 子命令：
  - `check`：验证服务可访问且当前 Flag 正常；返回结论。
  - `put`：把 `AWD_FLAG` 写入服务；成功返回 0。
- 退出码：`0=OK`、`1=MUMBLE`、`2=DOWN`、`3=CHECKER_ERROR`。超时按 DOWN 计，进程崩溃按 CHECKER_ERROR 计。
- 输出：stdout 首行 UTF-8 摘要（截断 1KB），展示到大屏与运维台；stderr 入日志（截断 8KB）。
- 执行隔离：独立进程组、cwd 为临时目录、超时杀整个进程组、清空非白名单环境变量、单 Checker 并发上限（默认每靶机 4，全局 64）。
- 附带示例：Python HTTP checker、文件型 pwn checker、forcAD 风格 wrapper。

### 9.2 内置 HTTP Checker

配置（`checker_config` jsonb）：

```json
{
  "url": "http://{host}:{port}/health",
  "method": "GET",
  "expected_status": [200, 204],
  "body_contains": "ok",
  "timeout_ms": 5000,
  "tls_skip_verify": false
}
```

只做 SLA，不负责 Flag 注入；若靶机 Flag 交付方式为 `file`，文件写入后仍可用健康检查作为 SLA 结论。需要校验 Flag 时使用脚本 Checker。

### 9.3 预检

- 脚本存在且可执行；内置 HTTP 配置可解析。
- 创建临时容器、注入 Flag、执行 `check`（若交付方式为 `checker` 再执行 `put`），成功则销毁临时容器。
- 预检失败给出具体原因与日志尾部。

## 10. API 面

REST JSON，路径前缀 `/api`。鉴权用会话 Cookie；写操作校验 `Origin`，管理端另带 CSRF token。

公开/选手：

```
POST   /api/auth/login | /logout | /register
POST   /api/auth/password            自助改密
GET    /api/auth/me
POST   /api/teams                    创建队伍
POST   /api/teams/join               邀请码加入
GET    /api/teams/:id | PATCH         队长管理
GET    /api/events/current           当前赛事与公告
GET    /api/me/gameboxes             本队实例（含端口、己方 Flag）
POST   /api/me/gameboxes/:id/reset   自助重置（若开启）
POST   /api/submissions              提交 Flag
GET    /api/me/submissions           本队提交记录
GET    /api/events/:id/scoreboard    排行榜（公开可读）
GET    /api/events/:id/scores/history
GET    /api/ws?topics=...            WebSocket
```

管理/裁判（前缀 `/api/admin`）：

```
GET/POST/PATCH/DELETE  /events, /events/:id/targets, /events/:id/teams
POST   /events/:id/transition        {action: preflight|start|pause|resume|finish|archive}
POST   /events/:id/teams/import      CSV
POST   /events/:id/preflight
GET    /events/:id/overview          容器健康、Checker 通过率、提交速率
POST   /gameboxes/:id/reset
POST   /events/:id/rounds/:seq/recompute
POST   /score-adjustments
GET    /audit-logs
GET/POST /bulletins
GET    /events/:id/export?format=csv|json
POST   /users/:id/reset-password
GET/PATCH /settings
```

WebSocket 主题：`scoreboard`、`gameboxes`、`submissions`、`bulletins`、`round`。连接时发全量快照与 `seq`，之后事件携带递增 `seq`；客户端断线重连后按 `seq` 补发或重新快照。大屏使用 `screen_token` 换取只读票据，不暴露普通会话。

## 11. 前端

### 11.1 技术栈

- React 19 + TypeScript（strict）+ Vite
- Tailwind CSS + shadcn/ui（Radix）
- TanStack Router（文件路由）+ TanStack Query + TanStack Table
- Motion（动画）、ECharts（图表）、Lucide（图标）、Sonner（通知）
- Zod + React Hook Form（表单）
- pnpm 管理；Vitest + Testing Library + Playwright 测试

### 11.2 设计语言

- 深色优先，青绿/紫色霓虹点缀；卡片玻璃感克制，正文对比度达 WCAG AA。
- 动画只用于转场、榜单重排（FLIP）、数字滚动、倒计时、状态切换；遵循 `prefers-reduced-motion`。
- 大屏模式：高对比、字号放大、隐藏导航；100 队列表虚拟化，动画只用 `transform` / `opacity`。
- 统一空状态、加载骨架、错误边界；管理端提供命令面板（`Cmd/Ctrl+K`）。

### 11.3 页面

选手端：登录/注册 → 队伍（创建/加入/审核状态）→ 赛事主页（状态、倒计时、公告）→ 我的靶机（地址、端口、己方 Flag、重置）→ 提交 Flag（单条/批量）→ 实时排行榜 → 我的提交记录与得分明细。

管理端：总览 → 开赛向导 → 赛事设置 → 靶机与 Checker → 队伍与导入 → 实时运维台（实例矩阵、重置、暂停、重算、加减分）→ 公告 → 审计 → 导出。

大屏：`/screen?token=...`；主榜单、分数竞赛曲线、SLA 热力矩阵、实时攻击流水、回合计时环、公告轮播。

## 12. 安全

- 密码 argon2id（参数可配），登录失败按账号 + IP 限流并渐进锁定。
- 账号：`allow_public_signup` 平台设置（默认 true）控制自助注册；管理员可创建/禁用账号、重置密码；用户可自助改密。
- 会话：随机 256-bit token，库中存哈希，HttpOnly + Secure（生产）+ SameSite=Lax，滑动过期与绝对过期并存；登录成功轮换会话 ID。
- CSRF：状态变更接口校验 `Origin`/`Referer` 与 CSRF token；WebSocket 握手校验会话与 Origin。
- RBAC：路由级 + 资源归属双重检查；管理接口默认拒绝。
- 输入：sqlc 参数化查询；请求体大小限制；Flag 与用户名长度限制；队标仅 png/jpeg/webp，≤2MB，重编码去除元数据。
- 容器：见 8.1；平台容器挂载 docker.sock 属高风险，文档要求专用主机、最小权限、可改用 rootless Docker/Podman。
- 秘密：`.env` 注入；`SECRET_KEY` 至少 32 字节；启动时校验强度，弱密钥拒绝启动。
- 审计：登录、状态切换、配置修改、重置、加减分、重算、导出全部记录，含操作者、IP、前后差异摘要。
- 隐私：不记录 Flag 明文到日志；提交日志只记哈希前缀。
- 速率限制：登录、注册、提交、WS 连接、大屏刷新。

## 13. 部署与运维

- `docker compose up -d` 启动 `platform`、`postgres`、`caddy`；`platform` 挂载 `/var/run/docker.sock` 与 `./checkers`。
- 环境变量：`APP_ENV`、`HTTP_ADDR`、`PUBLIC_BASE_URL`、`PUBLIC_HOST`、`DATABASE_URL`、`SECRET_KEY`、`ADMIN_BOOTSTRAP_TOKEN`、`CHECKER_DIR`、`PORT_RANGE_START`、`PORT_RANGE_END`、`LOG_LEVEL`、`TZ`。
- 首次启动：无平台管理员时开放 `/setup`，必须提供 `ADMIN_BOOTSTRAP_TOKEN`；创建后该入口关闭。
- 自检：`platform doctor` 检查 Docker 连通、端口池可用性、磁盘余量（镜像与日志）、DB 迁移版本、Checker 目录权限。
- 备份：`deploy/backup.sh` 执行 `pg_dump` 并归档上传目录；恢复流程写入文档。
- 日志：结构化 JSON 到 stdout，Compose 收集；关键任务（回合、检查、结算）带 `event_id`/`round_id` 便于检索。
- 容量参考：8 核 16GB 宿主机约 50 队 × 3 靶机，16 核 32GB 约 100 队 × 3 靶机（轻量镜像）；文档给出估算方法与超限告警。

## 14. 测试与验收

### 14.1 测试

- Go 单测：计分（fixed/split/扣分/并列）、状态机、Flag 规范化与哈希、提交校验、回合重算幂等。
- 集成：testcontainers-go 验证创建/重置/停止/对账/端口复用；Checker fixture 覆盖 ok/mumble/down/timeout/crash。
- API：httptest 覆盖角色矩阵、越权、CSRF、限流、暂停期间提交。
- 前端：Vitest 覆盖关键组件；Playwright 覆盖建赛→导入队伍→开赛→提交→榜单变化→结束导出，E2E 使用 fake orchestrator。
- 压测：k6 模拟 100 队 × 3 靶机持续提交与 WS 订阅，记录 API p95 与广播延迟。
- CI：golangci-lint、eslint、tsc、单测、集成、E2E、构建；Docker 不可用的环境跳过集成并明确标注。

### 14.2 验收标准

1. 全新主机 `docker compose up -d` 后 10 分钟内可创建赛事并开赛。
2. 10 队 × 2 靶机 × 3 回合完整跑通，分数与手工核对一致。
3. 比赛中手动 `docker kill` 一个靶机：该队下一回合防守分为 0，容器不自动复活，裁判重置后恢复。
4. 回合进行中重启平台：回合只结算一次，无重复加分，容器状态与 DB 一致。
5. 100 队 × 3 靶机压测（16 核 32GB 参考机）：API p95 < 200ms，WS 事件端到端 < 500ms（同一区域网络）。
6. 越权测试：队员无法读取他队 Flag/实例，未授权用户无法调用管理接口。
7. 审计日志能还原一次完整的“重置 + 加减分 + 重算”操作。

## 15. 里程碑

| 阶段 | 交付 | 退出条件 |
|---|---|---|
| M0 | 仓库骨架、Compose、迁移、认证、CI | 本地起服务，登录成功，CI 绿 |
| M1 | 赛事/队伍/靶机配置、管理端基础 | 可创建草稿赛事并导入队伍 |
| M2 | Docker 编排、预检、对账、重置 | 一键为队伍拉起靶机并可重置 |
| M3 | 回合引擎、Checker、Flag、计分、提交、快照 | 3 回合模拟赛分数正确 |
| M4 | WebSocket、大屏、选手端完整 | 大屏实时更新，断线可恢复 |
| M5 | 安全加固、审计、导出、文档、压测 | 验收标准 5/6/7 通过 |
| M6 | 演练赛验收 | 验收标准 1–4 通过，交付部署文档 |

## 16. 风险与假设

- **Docker socket 权限等于宿主机 root**：要求专用主机；文档明确风险；后续可切 rootless。
- **单机容量**：100 队 × 3 靶机接近单机上限；通过资源限制、镜像瘦身和容量告警缓解，多宿主机留待 v2。
- **Checker 质量决定比赛公平性**：提供示例与预检，但无法保证第三方脚本正确；文档要求赛前用真实队伍规模试跑。
- **容器镜像可信度**：仅允许主办方配置的镜像；建议私有 Registry，预检时记录镜像 digest。
- **WebSocket 扇出**：单实例内存 hub；1000 连接以内可控，超出需拆分只读广播或引入 Redis（v2）。
- **时钟**：回合与提交均以服务端时间为准，要求宿主机开启 NTP；前端倒计时允许 ±1s 误差。
- **假设**：部署环境为 Linux + Docker 24+，公网可访问 `PUBLIC_HOST` 的端口池；选手使用现代浏览器。

## 17. 待定项

无。实现阶段若发现需要调整，先更新本规格再改代码。
