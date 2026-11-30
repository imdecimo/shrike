# Shrike

现代化 AWD CTF 赛事平台。M5 运维部分（5A：审计/导出/备份/部署文档；5B：安全与反作弊）已完成；Playwright E2E、k6 压测与演练赛验收归 Plan 5C/M6。

## 环境要求

- Go 1.23+
- Node.js 22+、pnpm 9+
- PostgreSQL 16（本地由 Compose 提供）
- Docker Engine 24+（M2 靶机容器与本地 Compose 开发数据库）
- [sqlc](https://sqlc.dev)（`make generate` 与 `make ci` 需要）
- [golangci-lint](https://golangci-lint.run) v2（`make lint` 与 `make ci` 需要）

`make ci` 会调用 sqlc 与 golangci-lint，缺任意一个都会直接失败：

```bash
go install github.com/sqlc-dev/sqlc/cmd/sqlc@latest
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest
```

## 本地开发

```bash
docker compose -f deploy/docker-compose.dev.yml up -d
cp .env.example .env
# 在 .env 中填入（示例值是空的，配置层会拒绝占位符）：
#   SECRET_KEY=$(openssl rand -base64 32)
#   ADMIN_BOOTSTRAP_TOKEN=$(openssl rand -hex 32)
#   PUBLIC_HOST=127.0.0.1   # 预检要求非空，否则 preflight 的 public_host 项失败
set -a && . ./.env && set +a
make api
# 另一个终端：先装前端依赖（首次或 package.json 变化后），再起 Vite
pnpm -C web install
make web
```

打开 `http://localhost:5173/setup` 完成初始化，然后登录 `/login`。

## M1/M2 赛事后端

M1 打通了赛事从创建到 `ready` 的后端闭环，以及配套的管理端 UI；M2 在其上补齐靶机容器编排，见下一节。

### 功能

- 赛事生命周期：`draft → preflight → ready → running → …` 状态机；`transition` 的未知动作返回 400 `invalid_action`，当前状态不允许的已知动作返回 409 `invalid_transition`；仅 `draft` 状态可修改赛事设置与靶机，否则返回 409 `event_not_editable`。
- 预检：`POST /events/{id}/preflight` 在鉴权与赛事存在性检查通过后始终返回 200 与 `{"ok":bool,"checks":[...]}`，逐项检查 `public_host`、启用的靶机及其配置、已批准队伍，不改变赛事状态；启用的靶机若 `flag_delivery=none`，会额外给出 `warning:true` 的提示项（不影响 `ok`）。推进状态时，`POST /events/{id}/transition` 的 `preflight` 与 `ready` 动作会重新预检，未通过返回 400 `preflight_failed` 并附 `checks`，赛事状态保持不变。
- 赛事 staff：`admin`（可管理该赛事）与 `referee`（运维/裁判：可查看赛事、靶机、队伍与 Staff，并暂停/恢复赛事、重置实例、增减分与重算回合；不能结束赛事、对账/拉起实例或写公告）；平台管理员始终可管理。新建/删除赛事与增删 Staff 仅限平台管理员。赛事级接口先鉴权、再判断赛事是否存在。
- 队伍：创建、邀请码加入、成员管理；组织者仅在 `registration` 阶段可审批/驳回待审核队伍，否则返回 409 `registration_not_open`；同一用户在赛事内只能属于一支队伍。
- CSV 导入：整批事务导入，成功后一次性返回账号凭据。
- 靶机：镜像、端口、环境变量、资源限制、Flag 交付方式；Checker 支持 `script`（相对 `CHECKER_DIR` 的脚本，校验路径穿越、符号链接与可执行位）与 `builtin_http`（配置校验）。
- 审计：上述写操作写入 `audit_logs`，并带 `event_id`。

### API 流程示例

登录后浏览器持有 `shrike_session` cookie；所有写请求还需 `X-CSRF-Token`，其值来自 `/api/auth/me`（或登录响应）的 `csrf_token`。

```bash
BASE=http://localhost:8080
COOKIE='shrike_session=<登录得到的 cookie>'
CSRF='<csrf_token>'

# 1. 创建 draft 赛事
curl -s -X POST "$BASE/api/admin/events" \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF" -b "$COOKIE" \
  -d '{"name":"春季 AWD","registration_mode":"closed","round_duration_seconds":300,
       "rules":{"max_team_size":4}}'

# 2. 配置 script + file 靶机（checker_path 相对 CHECKER_DIR）
curl -s -X POST "$BASE/api/admin/events/1/targets" \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF" -b "$COOKIE" \
  -d '{"name":"web","image":"nginx:latest","internal_port":8080,
       "flag_delivery":"file","flag_file_path":"/flag",
       "checker_type":"script","checker_path":"web/check.sh",
       "cpu_limit":0.5,"memory_mb":256,"pids_limit":128,"attack_points":50}'

# 3. 导入队伍，响应即凭据 CSV
curl -s -X POST "$BASE/api/admin/events/1/teams/import" \
  -H 'Content-Type: text/csv' -H "X-CSRF-Token: $CSRF" -b "$COOKIE" \
  --data-binary @roster.csv -o credentials.csv

# 4. 预检（只读，始终 200；ok=false 时逐项看 checks）
curl -s -X POST "$BASE/api/admin/events/1/preflight" \
  -H "X-CSRF-Token: $CSRF" -b "$COOKIE"

# 5. 状态推进：transition 会重新预检，失败返回 400 preflight_failed + checks
curl -s -X POST "$BASE/api/admin/events/1/transition" \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF" -b "$COOKIE" \
  -d '{"action":"preflight"}'
curl -s -X POST "$BASE/api/admin/events/1/transition" \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF" -b "$COOKIE" \
  -d '{"action":"ready"}'
```

### CSV 格式与凭据

`roster.csv` 示例：

```csv
team_name,affiliation,captain_username,member_usernames
Blue Team,CS,alice,bob;carol
Red Team,EE,dave,
```

- 表头固定为 `team_name,affiliation,captain_username,member_usernames`；成员用 `;` 分隔，可为空。
- 单批最多 500 行、200 个不重复账号：每个新账号都要做一次 argon2id 哈希，200 个账号能在 30 秒请求期限内完成。超过 500 行返回 400 `invalid_csv`（字段 `rows`）；行数合法时，超过 200 个账号返回 400 `too_many_accounts`。
- 队名在赛事内唯一；同一用户名不能出现在多支队伍；成员数（含队长）不得超过 `rules.max_team_size`。
- 任一行校验失败整批回滚（400 `invalid_csv`，带行号与字段），不会留下半套名单。
- 成功返回 201 与附件 `credentials.csv`，列为 `username,password,team`：本次新建的账号带随机密码，已存在的账号密码列为空（平台不知道其原密码）。密码只在此响应出现一次，不落明文、不写审计。导入的队伍直接为 `approved`。

### 相关配置

- `PUBLIC_HOST`：靶机对外访问的主机名（不带协议），预检要求非空。本地 `.env.example` 中留空；生产 `deploy/docker-compose.yml` 使用 `PUBLIC_HOST: ${PUBLIC_HOST:-${PUBLIC_DOMAIN:-localhost}}`，未单独设置时依次回退到 `PUBLIC_DOMAIN`、`localhost`（与 Caddy 一致）。
- `CHECKER_DIR`：Checker 脚本根目录，默认 `./checkers`，Compose 中只读挂载为 `/checkers`。`checker_path` 必须是相对它的路径，绝对路径、`..` 越界、指向目录或不可执行文件都会被拒绝。

### M1 边界

M1 只做配置与校验：不创建靶机容器、不生成 Flag、不产生回合、不执行 Checker。容器编排、Checker 执行、端口池、对账与重置由 M2（见下文“M2 靶机编排”）提供；回合、Flag 轮换、计分、提交与实时榜单仍待后续计划。`internal/httpapi/m1_flow_test.go` 是覆盖“建赛 → 配靶机 → 导入队伍 → 预检 → ready”的可重复验收测试。

## M2 靶机编排

M2 在 M1 的配置闭环上打通容器生命周期：平台按“已批准队伍 × 已启用靶机”创建 GameBox，事务性分配端口，支持单实例重置、事件级对账与归档回收。

### 功能

- **批量拉起**：`POST /api/admin/events/{id}/gameboxes/provision` 入队 `gamebox.provision`，立即返回 `202 {"job_id":...}`；worker 按 `GAMEBOX_CONCURRENCY` 并发创建缺失实例，已有运行实例跳过，失败实例标记 `error` 并可在下次重试。已 `stopped`/`removed` 的实例不会被自动复活，需用 reset 显式重建。
- **实例查询**：`GET /api/admin/events/{id}/gameboxes` 返回队伍、靶机、内部端口、宿主端口、容器 ID、状态与错误；不返回 Flag 字段。
- **单实例重置**：`POST /api/admin/gameboxes/{id}/reset` 删除旧容器并用同一端口重建；端口被外部进程占用时重新分配并返回 `port_changed:true`。并发 reset 只有一个成功，另一个返回 409 `gamebox_busy`。平台管理员、赛事 admin 与赛事 referee 都可重置（spec §3）；referee 不能拉起或对账。
- **对账**：`POST /api/admin/events/{id}/gameboxes/reconcile` 核对容器状态与端口；平台启动时也会对 `ready/running/paused/finished` 赛事自动对账。缺失容器标记 `error`，退出的容器标记 `stopped`，孤儿容器只报告不自动删除。
- **生命周期副作用**：`start` 入队 provision；`finish` 按 `teardown_delay_seconds` 入队延迟停止；`archive` 取消未执行的 gamebox 任务并立即回收容器、端口和事件网络。
- **Docker 预检**：预检在配置校验之外，为每个启用靶机拉取/检查镜像、创建临时容器、写入或注入 Flag、执行 Checker，然后销毁临时容器。失败信息会带上镜像、容器或 Checker 的具体原因与容器日志尾部。
- **持久任务**：`jobs` 表保存任务，进程重启后继续；启动时把所有 `running` 任务当作上一个进程遗留的孤儿重新入队（部署按单实例假设）。
- **Checker 执行器**：脚本 Checker 在独立进程组中运行，超时杀整个进程组；退出码 `0/1/2/3` 映射 `ok/mumble/down/error`；内置 HTTP Checker 校验状态码与正文。环境变量仅暴露白名单中的 `AWD_*`。

### 新增配置

- `WORKER_CONCURRENCY`（默认 4，1–32）：worker goroutine 数。
- `GAMEBOX_CONCURRENCY`（默认 4，1–32）：单次 provision 内并发创建容器数。
- `GAMEBOX_RUNTIME`（默认 `docker`）：`fake` 仅用于 E2E/压测，`APP_ENV=production` 时拒绝启动。
- `COOKIE_SECURE`：会话 Cookie 的 Secure 标志，生产默认 `true`；仅在可信内网用纯 HTTP 访问时设为 `false`，否则浏览器会丢弃会话 Cookie。
- Docker Engine 24+，平台容器必须挂载 `/var/run/docker.sock`；启动时 `Ping` 失败会直接退出。

### 运行镜像

- 平台运行镜像基于 Alpine，自带 `/bin/sh`、`bash`、`python3` 与 CA 证书；Checker 脚本可使用这些解释器，也可放置静态二进制（脚本的 `checker_path` 仍须相对 `CHECKER_DIR` 且可执行）。
- 平台进程以 UID 10001 的 `shrike` 用户运行，通过 Compose 的 `group_add` 加入宿主机 docker 组；`DOCKER_GID` 必须与 `stat -c '%g' /var/run/docker.sock` 一致，否则 `docker.sock` 不可读，启动时 `Ping` 失败退出。
- 若不想授予平台进程 docker 组，可改用 rootless Docker 或 Docker socket proxy；v1 文档只覆盖 `group_add` 方案。

### API 示例

```bash
BASE=http://localhost:8080
COOKIE='shrike_session=<...>'
CSRF='<...>'

# 入队批量拉起（事件需 ready/running/paused）
curl -s -X POST "$BASE/api/admin/events/1/gameboxes/provision" \
  -H "X-CSRF-Token: $CSRF" -b "$COOKIE"

# 查看实例
curl -s "$BASE/api/admin/events/1/gameboxes" -b "$COOKIE"

# 重置一个实例
curl -s -X POST "$BASE/api/admin/gameboxes/12/reset" \
  -H "X-CSRF-Token: $CSRF" -b "$COOKIE"

# 对账
curl -s -X POST "$BASE/api/admin/events/1/gameboxes/reconcile" \
  -H "X-CSRF-Token: $CSRF" -b "$COOKIE"
```

### 容器与端口

- 每场赛事一个 bridge 网络 `awd-evt-<event_id>`；容器名 `awd-evt-<event>-t<team>-tg<target>`。
- 容器非特权、`CapDrop: ALL`、`no-new-privileges`、`RestartPolicy: no`。
- 端口从 `PORT_RANGE_START..PORT_RANGE_END` 事务性分配；重置优先复用原端口。
- 归档后容器、端口分配与事件网络全部释放；未回收实例时删除赛事返回 409 `gameboxes_exist`。

### M2 边界

M2 尚无回合、Flag 轮换、提交校验、计分与实时榜单；`gameboxes.current_flag_*` 字段留给 M3。M2 只提供实例操作 API，实例矩阵 UI 已由 M4 运维台补齐（见下文“M4 选手端与运维台”）。

### Docker 集成测试

```bash
TEST_DOCKER=1 TEST_DOCKER_IMAGE=busybox:1.36 \
  go test ./internal/gamebox -run TestDockerLifecycle -v
```

未设置 `TEST_DOCKER` 时该测试 SKIP；CI 不要求 Docker-in-Docker。

## M3 回合、Flag 与计分

M3 把 M2 的容器生命周期接成完整 AWD 比赛：按回合轮换 Flag、调度 Checker、接收提交、结算分数并维护排行榜快照。`internal/round/three_round_test.go` 是覆盖“2 队 × 3 回合”的可重复验收测试（蓝队累计 90、红队累计 240、共 6 条快照）。

### 回合

- 默认回合计时 300 秒（事件配置 60–1800 秒）。`start` 同时入队 `gamebox.provision` 与 `round.start`；`round.start` 先创建 `scheduled` 回合行，再执行 provisioning（仅第 1 回合），校验赛事仍为 `running` 后启动回合。
- 回合状态：`scheduled → running → settling → settled`；同一赛事最多一个进行中的回合。
- `pause` 立即冻结回合计时并取消待执行的 `round.settle`；暂停期间到达的 `round.start` 只保留 `scheduled` 回合行而不启动，`resume` 会重新入队；`resume` 按暂停时长顺延 `ended_at` 并重新入队；若无暂停中的回合，`resume` 会按最新回合重新武装 `round.start`。`finish` 立即结算当前回合且不创建下一回合。
- 结算前等待 Checker 结果，默认最多 60 秒（`SETTLE_TIMEOUT_SECONDS`，5–600）；超时实例按失败计并写入 `check_results.status='error'`。
- 结算完成后若赛事仍 `running`，自动创建下一回合并入队 `round.start`；暂停/结束时仍会落定当前回合，只是不再创建下一回合。
- `CHECK_WORKER_CONCURRENCY`（默认 16，1–64）控制 Checker 执行并发；容器/回合任务仍由 `WORKER_CONCURRENCY` 控制，两类任务独立消费同一队列。

### Flag

- 格式为 `<flag_format>{32 位小写十六进制}`；每次回合轮换。
- 明文只以 AES-256-GCM 密文保存，同时保存 SHA-256 哈希；密钥由 `SECRET_KEY` 经 HKDF-SHA256 派生。
- 交付方式：`file` 写入 `flag_file_path`；`checker` 调用 `Checker.Put`；`none` 不交付（预检告警）。
- 选手接口只在 `rules.show_own_flag=true` 时返回本队当前 Flag；任何接口/日志/审计不返回他队 Flag。

### Checker 与 SLA

- `checker.check` job 为每个运行中的 gamebox 执行检查；脚本 Checker 在独立进程组中运行，超时杀整个进程组。
- 每次尝试写一行 `check_results`；内部重试次数与间隔来自 `rules.checker_retries`/`checker_grace_seconds`。
- 每回合每个 gamebox 以最后一次检查作为 SLA 结论；`ok` 得防守分，`mumble`/`down`/`error` 不得分，`down_penalty>0` 时额外扣分。

### 计分与排行榜

- 攻击分 `fixed`：每个有效提交得靶机 `attack_points`；`split`：按该 Flag 的有效提交队伍数均分，向下取整，余数给首个提交。
- 防守分、手动调整、跨回合累计；排名按累计分降序、最后得分时间升序、队伍创建时间升序。
- `GET /api/events/{id}/scoreboard` 返回最新快照；`GET /api/events/{id}/scores/history` 返回全部回合历史。
- 裁判可 `POST /api/admin/score-adjustments` 加减分；已结算回合的调整需要 `POST /api/admin/events/{id}/rounds/{seq}/recompute` 才计入累计。重算会级联更新后续已结算回合。

### 选手与公开 API

```bash
GET  /api/events/current
GET  /api/me/gameboxes          # 本队实例、端口、己方 Flag
GET  /api/me/submissions        # 本队提交记录
POST /api/submissions           # {"flag":"flag{...}"}
GET  /api/events/{id}/scoreboard
GET  /api/events/{id}/scores/history
```

### 安全与限流

- 提交需登录且属于已批准队伍；同一队伍同一回合对同一实例只能成功一次（唯一索引兜底）。
- 默认每队 10 次/分钟提交限流；格式错误也计入限流。
- Flag 明文不写日志；提交日志只记录哈希/结果。
- 审计查看、导出与备份/部署文档已在 Plan 5A 完成；反作弊告警已在 Plan 5B 完成；Playwright E2E、k6 压测与演练验收归 Plan 5C/M6。实时临时榜、WebSocket、大屏、选手端与管理端实时运维台已在 M4 实现。

### 已知边界

- M3 不改变 M2 的容器编排；重置/对账仍由 M2 API 提供。
- 回合重算为同步 API；大规模赛事重算性能在 Plan 5C 压测。
- 多实例部署不在 v1 范围；事件锁为进程内单实例锁。

## 管理端 UI（M1）

前端代码在 `web/`（React 19 + TanStack Router/Query + Tailwind），`pnpm -C web build` 的产物输出到 `internal/webui/dist` 并由 Go 服务内嵌：开发时用 Vite（`make web`，默认代理 `:8080`），生产/验收时直接访问平台端口即可，无需单独部署前端。

管理端分为平台区与赛事区：平台区 `/admin`（概览、赛事、用户、审计），赛事区 `/admin/events/:id/{overview,targets,teams,staff,ops,audit,export,settings}`；选手端 `/play` 只保留比赛、我的队伍、实时榜单。旧 `/admin/events/:id/live` 会重定向到 `/ops`。

### 路由

| 路由 | 说明 |
|---|---|
| `/setup` | 首次初始化：用 `ADMIN_BOOTSTRAP_TOKEN` 创建第一个平台管理员 |
| `/login` | 登录；已有会话时会自动带上 CSRF 令牌 |
| `/admin` | 平台概览；平台侧栏提供概览、赛事、用户、审计四项 |
| `/admin/events` | 赛事列表；平台管理员可内联创建，其他 Staff 只看到自己参与的赛事与只读提示 |
| `/admin/events/{id}` | 重定向到 `/admin/events/{id}/overview` |
| `/admin/events/{id}/{overview,targets,teams,staff,ops,audit,export,settings}` | 赛事工作区子页面，由赛事侧栏切换 |

### 能力

- **赛事列表**：状态、报名模式、回合时长与开始时间；只有平台管理员能看到“新建赛事”，其他账号看到只读提示与自己的 Staff 赛事；创建成功后直接进入详情，后端字段错误逐项显示。
- **赛事头部与概览**：工作区头部显示赛事名、状态徽章、导出、删除与当前允许的生命周期动作（仅平台管理员或该赛事 admin 可见）；`运行预检` 只读展示逐项报告（不改变状态），`运行预检并进入预检态` 失败时保留 `checks` 报告。概览页展示报名模式、时间与计分摘要；设置页表单仅在 `draft` 且当前账号有管理权限时可编辑，其余情况只读。
- **靶机**：仅 `draft` 且有管理权限可新增/编辑/删除；支持 `script` 与 `builtin_http` Checker，环境变量与 `checker_config` 在提交前做 JSON 校验，后端字段错误逐项显示；无权限或非草稿状态隐藏编辑入口并显示只读提示，权限收紧后已打开的编辑器会自动关闭。
- **队伍**：有管理权限时 `draft` / `registration` 可导入 CSV，`registration` 可通过/拒绝待审核队伍；导入成功自动下载 `credentials.csv`，下载失败会提示“队伍已导入，但凭据文件下载失败”并提供“重新下载凭据”按钮；导入失败显示后端返回的行号与字段错误；裁判或其他状态只读。
- **Staff**：平台管理员按已注册用户名添加/删除 event `admin` 或 `referee`，列表显示角色；其他账号只读。
- UI 的隐藏与只读只是提示；所有写操作仍由后端鉴权、状态机与 `draft` 约束兜底，直接调用 API 会得到 403 或 409。

### 角色可见性

- **平台管理员**：创建/删除赛事、管理 Staff，并拥有全部赛事的管理权限。
- **赛事 admin**（Staff 角色 `admin`）：管理该赛事的设置、靶机、队伍、CSV 导入、预检与生命周期；不能创建或删除赛事，也不能增删 Staff。
- **赛事 referee**（Staff 角色 `referee`）：运维/裁判角色。可查看赛事详情、设置、靶机、队伍与 Staff 列表；工作区的配置编辑仍为只读，运维操作集中在 `/admin/events/:id/ops`：暂停/恢复赛事、重置实例、加减分、重算回合、查看公告。结束赛事、对账/拉起实例与公告写仅限 `admin`/`platform_admin`。
- 非 Staff 访问详情显示“无权访问”；赛事不存在时显示“赛事不存在”。赛事列表按后端返回，非平台管理员只看到自己作为 Staff 参与的赛事。

### CSV 导入与凭据

导入表头固定为 `team_name,affiliation,captain_username,member_usernames`，成员用 `;` 分隔、可为空；单批最多 500 行 / 200 个账号（详见上文“CSV 格式与凭据”）。成功后浏览器下载 `credentials.csv`（`username,password,team`）：新账号带随机密码，已存在账号密码列为空，密码只在这一次响应中出现。

### UI 边界（M1）

当前 UI 覆盖 M1 的配置与预检闭环：游戏实例矩阵 UI 由 M4 运维台提供（M2 后端 API 之上）；回合、比分与 Flag 下发的后端接口已由 M3 提供（见上文“M3 回合、Flag 与计分”）；M4 提供大屏、实时 API、选手端与管理端实时运维台（Plan 4A/4B）。

## M4 实时与大屏（Plan 4A）

M4 在 M3 的回合与计分之上加入实时事件流和大屏：每个赛事一个进程内 hub，WebSocket 按主题推送快照与增量事件；`/screen?token=…` 用赛事凭证只读展示比赛现场。

### WebSocket

- 接口：`GET /api/ws?event_id=&topics=scoreboard,gameboxes,submissions,bulletins,round&since=&token=`；`topics` 省略时默认订阅 `scoreboard,round,submissions,bulletins`。
- 每赛事全局递增 `seq`；连接后先发全量 `snapshot`，`since` 仍在环形缓冲内则补发 `seq > since` 的事件，`since` 早于缓冲或大于当前 `seq` 时退回快照。
- 生产环形缓冲 512 条事件，每个订阅者 64 条发送缓冲；写不进去的慢订阅者会被断开，客户端重连后按 `since` 追平或重新收到快照。
- 鉴权：登录会话（赛事 Staff 或本赛事选手）或 `token=<events.screen_token>`；`gameboxes` 只对 Staff 与大屏凭证开放，选手订阅时会移除该主题，只订阅它则返回 403；禁用账号返回 403。
- 前端 `web/src/lib/realtime.ts` 断线后指数退避重连，并带上最后收到的 `seq` 作为 `since`。

### 大屏

- `/screen?token=<events.screen_token>` 为独立只读布局：排行榜、积分曲线、回合时钟、SLA 矩阵、攻击流水与公告轮播。
- `GET /api/screen/:token` 校验凭证并返回赛事元数据（id、名称、状态、回合计时、主题列表），不返回凭证本身、Flag 等敏感字段。
- 匿名观众使用大屏凭证访问：凭证在 URL 中明文传递，任何拿到该 URL 的人都能看到这个赛事的实时数据，因此它只是访问凭证、不是严格的访问控制；当前版本没有重新生成入口，凭证在创建赛事时生成，可由赛事管理员从赛事详情接口获取。
- 有意偏差：大屏积分曲线使用原生 SVG，不引入 ECharts；规格中的 ECharts 仅作为可视化参考。

### 公告

- `GET /api/events/:id/bulletins` 只返回已发布公告；管理端 `/api/admin/events/:id/bulletins` 支持草稿、发布、更新与删除，变更通过 `bulletins` 主题实时广播。

### 临时榜

- 最新已结算累计分 + 本回合攻击分 + 本回合调整分；`fixed` 每次提交计目标分，`split` 按被攻陷靶机去重队伍均分、余数给最早提交。

### 运维总览

- `GET /api/admin/events/:id/overview` 返回 gamebox/check 状态计数、当前回合与最近一分钟提交数。

### 运行边界（Plan 4A）

- 单实例内存 hub（无 Redis）；多实例部署不在 v1 范围。
- 选手端与运维台已在 Plan 4B 完成（见下节）；审计查看、导出与备份/部署文档已在 Plan 5A 完成，反作弊告警已在 Plan 5B 完成；Playwright E2E、k6 压测与演练验收归 Plan 5C/M6。

## M4 选手端与运维台（Plan 4B）

Plan 4B 在 4A 的实时 hub 之上补齐浏览器端闭环：选手不再需要命令行，可自助建队、查看靶机与自己的 Flag、提交 Flag 并看实时榜单；Staff 在运维台里完成比赛期间的监控与操作。

### 选手端

- `/play`：我的靶机（端口、己方 Flag、状态）、单个/批量提交 Flag、自助重置、最近提交与本场公告；未入队时引导到队伍页。
- `/play/team`：报名期建队/凭邀请码入队，队长可查看成员、移除成员、修改队名与归属；报名关闭后隐藏建队/入队入口。
- `/play/scoreboard`：实时排行榜、回合时钟与公告，数据经 WebSocket 推送。登录用户须属于本场赛事的队伍才能订阅；未入队时只提示先去队伍页加入，不建立连接。
- 选手只读取“可参与赛事”：`registration`/`ready`/`running`/`paused`/`finished` 中最新一场（`GET /api/player/event`），进行中的状态优先（`running` > `paused` > `registration` > `ready` > `finished`），因此已结束的赛事仍可查看最终成绩；报名期即可建队/入队。非平台管理员的首页重定向到 `/play`。

### 提交与自助重置

- 批量提交 `POST /api/submissions/batch`：一次 1–50 条，返回逐条结果（成功带分数与回合，失败带 `code`/`message`），整批只消耗一个请求令牌；在此之上每个 Flag 还消耗每队一个令牌桶（容量 50、每 6 秒补 1，持续速率约 10 个/分钟），超出的条目返回 `rate_limited`；单条 `POST /api/submissions` 与批量共享每队 10 次/分钟的限流。
- 自助重置 `POST /api/me/gameboxes/:id/reset`：仅当赛事规则 `self_reset=cooldown` 时可用，同一实例 60 秒冷却；只能重置本队实例（他队实例一律 404），实例正忙或赛事状态不允许时返回 409。
- 选手端不提供对账/拉起等编排操作，也不显示他队 Flag；`GET /api/me/submissions` 返回类型化的提交记录（回合、靶机、受害队伍、是否有效、原因、分数）。

### 运维台

- `/admin/events/:id/ops`：该赛事 Staff 专用（平台管理员、`admin`、`referee`）。赛事工作区头部提供“进入实时运维台”入口；旧 `/admin/events/:id/live` 重定向到这里。
- 页面包含总览卡片（靶机/检查/提交计数）、实例矩阵（实时状态、检查结论、重置按钮）、回合时钟、实时排名、回合操作（暂停/恢复/结束、重算、加减分与回显）、公告面板与攻击动态。
- 操作后自动刷新相关查询：重置/对账/拉起刷新实例矩阵与总览；暂停/恢复/重算/加减分刷新回合、调整记录与总览；回合切换时也通过 WebSocket 触发刷新。
- 对已结算回合加减分会提示“需要重算”，赛事处于 `paused`/`finished` 时可直接触发重算；可对指定回合并向后级联重算已结算回合，运维台默认从最早的已结算回合开始。

#### 权限矩阵

| 操作 | referee | admin / platform_admin |
|---|---|---|
| 查看总览、实例矩阵、回合、公告、攻击动态 | ✓ | ✓ |
| 暂停 / 恢复 | ✓ | ✓ |
| 重置实例 | ✓ | ✓ |
| 加减分 | ✓ | ✓ |
| 重算（赛事需暂停或结束） | ✓ | ✓ |
| 结束赛事 | — | ✓ |
| 对账 / 拉起缺失实例 | — | ✓ |
| 公告草稿 / 发布 / 修改 / 删除 | — | ✓ |
| 修改赛事设置/靶机、队伍审批、CSV 导入 | — | ✓ |
| 新建/删除赛事、增删 Staff | — | 仅 platform_admin |

UI 的隐藏只是提示：referee 若直接调用结束赛事、对账、拉起或公告写接口，后端返回 403；`POST /admin/events/:id/transition` 对 referee 只放行 `pause`/`resume`。

### 实时主题

- 选手端只用 `scoreboard,round,bulletins`；运维台订阅全部五个主题（`scoreboard,gameboxes,submissions,bulletins,round`）。后端会把非 Staff 连接中的 `gameboxes` 主题移除，只订阅它则返回 403。
- 新增/变更的只读端点：`GET /api/player/event`、`GET /api/player/team`、`GET /api/admin/events/:id/rounds/:seq/adjustments`。

### 边界（Plan 4B）

- 审计查看、导出与备份/部署文档已在 Plan 5A 完成；反作弊告警已在 Plan 5B 完成；Playwright E2E、k6 压测与演练验收归 Plan 5C/M6。备份与恢复见 [docs/backup-restore.md](docs/backup-restore.md)。
- 选手端自助重置只在赛事开启 `self_reset=cooldown` 时出现，其余重置仍由裁判在运维台操作；结束赛事、对账/拉起与公告写仍只属于 `admin`/`platform_admin`。
- 单实例内存 hub，多实例部署不在 v1 范围。

部署、容量与升级：见 [docs/deploy.md](docs/deploy.md)；备份恢复见 [docs/backup-restore.md](docs/backup-restore.md)。

## M5 运维就绪（Plan 5A）

M5 运维部分（5A）已完成：审计查看、CSV 导出、备份恢复、doctor 迁移/备份检查与部署文档。安全与反作弊（5B）见下节；Playwright E2E、k6 压测与演练赛验收归 Plan 5C/M6。

### M5 验收记录（Plan 5A）

- 审计：`GET /api/admin/audit`（按赛事/动作/游标）；赛事工作区「审计」页与平台「审计」页。
- 审计复盘步骤见 [docs/audit-replay.md](docs/audit-replay.md)。
- 导出：`/api/admin/events/:id/export/{scores,submissions,audit}.csv`，UTF-8 BOM，导出动作写审计。
- 备份：`deploy/backup.sh`（`--dry-run` 可预演），恢复流程见 `docs/backup-restore.md`；开发库为空，另在 scratch 库做了带数据演练：users/events/teams/audit_logs 计数一致，schema_migrations 为 5 且 dirty=f。
- 自检：`platform doctor` 增加迁移版本检查与备份目录检查（仅在设置 BACKUP_DIR 时检查备份目录）。
- 边界（5A 当时）：反作弊告警、Playwright E2E、k6 压测与演练赛验收归后续计划；其中反作弊告警已由 Plan 5B 交付（见下节）。

### M5 安全与反作弊（Plan 5B）

- 反作弊只告警：共享 Flag、IP 聚集、提交量异常，管理端运维台可见；`volume_spike` 用总体 σ，需 ≥11 支有提交的队伍才可能触发，10 队演练不会出现该告警。
- WS 每用户每赛事最多 5 条连接；大屏 token 按“token + 赛事 + 客户端 IP”计，每个 IP 最多 10 条；Origin 允许 `PUBLIC_BASE_URL`；空闲赛事状态回收。
- 验收 6/7：权限矩阵测试（`TestSecurityMatrix`、`TestPlayerOwnFlagVisibility`）与审计复盘（`TestAuditReplayResetAdjustRecompute`、`docs/audit-replay.md`）。
- 安全说明见 [docs/security.md](docs/security.md)；Playwright E2E、k6 压测与演练验收归 Plan 5C/M6。

### M5 E2E 与压测（Plan 5C）

- Playwright E2E：`pnpm -C web test:e2e`（fake 运行时 + 独立 `shrike_e2e` 库），覆盖建赛→导入队伍→开赛→提交→榜单→结束导出。
- k6 压测：`deploy/loadtest/k6.js`，`SCALE=smoke|full`；阈值与基线见 [docs/loadtest.md](docs/loadtest.md)。
- 验收 5：提交 p95 < 200ms、WS 快照 p95 < 500ms；广播分发用 `BenchmarkHubPublishFanout` 记录。
- 验收 6/7 已在 Plan 5B 完成；M6 验收 1–4 已按 [docs/rehearsal.md](docs/rehearsal.md) 完成一次本机演练（10 队 × 2 靶机 × 3 回合，2026-12-01），记录见该文档。

前置：E2E 脚本覆盖 `E2E_ADMIN_DSN` / `E2E_DATABASE_URL`，默认连 `localhost:55432`；若用仓库默认的 `make db-up`（5432），先导出：

```bash
E2E_ADMIN_DSN='postgres://shrike:shrike@localhost:5432/postgres?sslmode=disable' \
E2E_DATABASE_URL='postgres://shrike:shrike@localhost:5432/shrike_e2e?sslmode=disable' \
bash web/e2e/serve.sh
```

也可用 `POSTGRES_PORT=55432 make db-up` 让开发实例监听 55432。

## 检查

```bash
make ci
```

`make ci` 依次执行 generate → lint → test → build。它不会设置 `TEST_DATABASE_URL`，因此未导出该变量时数据库相关测试会跳过而不是失败；要连上真实数据库跑一遍：

```bash
make test-db TEST_DATABASE_URL='postgres://shrike:shrike@localhost:5432/shrike?sslmode=disable'
```

`make smoke` 跑的是真实端到端流程，需要满足：

- 已有一个监听 `:8080` 的服务实例（`make api` 或 `./bin/platform`）；
- 该实例连的是**全新数据库**：`/api/setup/status` 返回 `needs_setup`，已初始化过的库会在第 2 步失败；
- `ADMIN_BOOTSTRAP_TOKEN` 已 export 到执行 `make` 的 shell，且与服务端配置一致。

```bash
export ADMIN_BOOTSTRAP_TOKEN=smoke-token
make smoke
```

## 生产部署（单机 Compose）

完整说明（拓扑、环境变量、TLS/域名、端口与防火墙、容量估算、升级与日志）见 [docs/deploy.md](docs/deploy.md)；下面是首次启动的最短路径。

```bash
cp deploy/.env.example deploy/.env
# 生成三个密钥并填入 deploy/.env：
openssl rand -hex 24     # POSTGRES_PASSWORD，必须 URL-safe（不含 @ : / ? #），会原样拼进 DATABASE_URL
openssl rand -base64 32  # SECRET_KEY，至少 32 字节
openssl rand -hex 32     # ADMIN_BOOTSTRAP_TOKEN，一次性初始化令牌
# 再设置 PUBLIC_DOMAIN 与 PUBLIC_BASE_URL（例如 ctf.example.com 与 https://ctf.example.com）
# 平台容器以非 root 运行，需要加入宿主机 docker 组才能读写 /var/run/docker.sock：
export DOCKER_GID=$(stat -c '%g' /var/run/docker.sock)
docker compose -f deploy/docker-compose.yml up -d --build
docker compose -f deploy/docker-compose.yml exec platform /platform doctor
```

首次部署后访问 `https://<PUBLIC_DOMAIN>/setup`，用 `ADMIN_BOOTSTRAP_TOKEN` 创建第一个平台管理员。初始化完成后建议把该令牌从 `deploy/.env` 删除，再 `docker compose -f deploy/docker-compose.yml up -d` 让平台以空令牌重启（空令牌在已有管理员时是允许的）。

平台、Postgres、Caddy 均配置了 `restart: unless-stopped`。平台健康检查由 `/platform healthcheck` 在容器内请求自己的 `/readyz`（不依赖镜像内的 curl 或 shell），Caddy 等平台健康后才启动。

生产环境的 `TRUST_PROXY=true` 只信任 Caddy 追加在 `X-Forwarded-For` 最右侧的一跳；Caddy 会剥掉客户端自带的 `X-Real-IP` 与 `True-Client-IP`，平台在任何配置下都不采信这两个头。

备份与恢复：见 [docs/backup-restore.md](docs/backup-restore.md)。

### 关于 docker.sock（安全边界）

平台容器挂载了宿主机的 `/var/run/docker.sock`，M2 起真正用它创建/删除靶机容器。这等价于宿主机 root 权限：能借助平台容器执行任意操作的人即可接管宿主机。

- 只把平台部署在**专用宿主机**上，不要与其它业务混部；
- 用防火墙或内网入口限制谁能访问平台，不要把管理界面直接暴露到公网；
- 不要给平台容器追加其它宿主机权限（privileged、额外挂载等）；
- 平台进程以 UID 10001 运行，仅通过 `group_add` 获得 docker 组权限（见上文“运行镜像”）；若不想授予 docker 组，可改用 rootless Docker 或 Docker socket proxy，只开放必需 API。

设计文档见 `docs/superpowers/specs/`，实施计划见 `docs/superpowers/plans/`。
