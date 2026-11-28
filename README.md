# Shrike

现代化 AWD CTF 赛事平台（开发中，当前为 M1 赛事后端：赛事生命周期、队伍与靶机配置）。

## 环境要求

- Go 1.23+
- Node.js 22+、pnpm 9+
- PostgreSQL 16（本地由 Compose 提供）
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

## M1 赛事后端

M1 打通了赛事从创建到 `ready` 的后端闭环（管理端界面在 2B）。

### 功能

- 赛事生命周期：`draft → preflight → ready → running → …` 状态机；`transition` 的未知动作返回 400 `invalid_action`，当前状态不允许的已知动作返回 409 `invalid_transition`；仅 `draft` 状态可修改赛事设置与靶机，否则返回 409 `event_not_editable`。
- 预检：`POST /events/{id}/preflight` 在鉴权与赛事存在性检查通过后始终返回 200 与 `{"ok":bool,"checks":[...]}`，逐项检查 `public_host`、启用的靶机及其配置、已批准队伍，不改变赛事状态；启用的靶机若 `flag_delivery=none`，会额外给出 `warning:true` 的提示项（不影响 `ok`）。推进状态时，`POST /events/{id}/transition` 的 `preflight` 与 `ready` 动作会重新预检，未通过返回 400 `preflight_failed` 并附 `checks`，赛事状态保持不变。
- 赛事 staff：`admin`（可管理赛事）与 `referee`（只读）；平台管理员始终可管理。赛事级接口先鉴权、再判断赛事是否存在。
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

### 已知边界

M1 只做配置与校验：不创建靶机容器、不生成 Flag、不产生回合、不执行 Checker。这些能力由 M2（Docker 编排、Checker 执行、端口池、对账与重置）与 2C 接续，管理端界面在 2B。`internal/httpapi/m1_flow_test.go` 是覆盖“建赛 → 配靶机 → 导入队伍 → 预检 → ready”的可重复验收测试。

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

```bash
cp deploy/.env.example deploy/.env
# 生成三个密钥并填入 deploy/.env：
openssl rand -hex 24     # POSTGRES_PASSWORD，必须 URL-safe（不含 @ : / ? #），会原样拼进 DATABASE_URL
openssl rand -base64 32  # SECRET_KEY，至少 32 字节
openssl rand -hex 32     # ADMIN_BOOTSTRAP_TOKEN，一次性初始化令牌
# 再设置 PUBLIC_DOMAIN 与 PUBLIC_BASE_URL（例如 ctf.example.com 与 https://ctf.example.com）
docker compose -f deploy/docker-compose.yml up -d --build
docker compose -f deploy/docker-compose.yml exec platform /platform doctor
```

首次部署后访问 `https://<PUBLIC_DOMAIN>/setup`，用 `ADMIN_BOOTSTRAP_TOKEN` 创建第一个平台管理员。初始化完成后建议把该令牌从 `deploy/.env` 删除，再 `docker compose -f deploy/docker-compose.yml up -d` 让平台以空令牌重启（空令牌在已有管理员时是允许的）。

平台、Postgres、Caddy 均配置了 `restart: unless-stopped`。平台健康检查由 `/platform healthcheck` 在容器内请求自己的 `/readyz`（distroless 镜像没有 shell/curl），Caddy 等平台健康后才启动。

生产环境的 `TRUST_PROXY=true` 只信任 Caddy 追加在 `X-Forwarded-For` 最右侧的一跳；Caddy 会剥掉客户端自带的 `X-Real-IP` 与 `True-Client-IP`，平台在任何配置下都不采信这两个头。

### 关于 docker.sock（安全边界）

平台容器挂载了宿主机的 `/var/run/docker.sock`，供 M2 的目标编排使用（M1 尚未调用，只有 `doctor` 检查它存在）。这等价于宿主机 root 权限：能借助平台容器执行任意操作的人即可接管宿主机。

- 只把平台部署在**专用宿主机**上，不要与其它业务混部；
- 用防火墙或内网入口限制谁能访问平台，不要把管理界面直接暴露到公网；
- 不要给平台容器追加其它宿主机权限（privileged、额外挂载等）；
- M2 将改用 Docker socket proxy，只开放必需 API，替代直接挂载。

设计文档见 `docs/superpowers/specs/`，实施计划见 `docs/superpowers/plans/`。
