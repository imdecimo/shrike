# Shrike 运维与使用手册（Agent 版）

面向下一个接手本项目的 agent：读完这一份即可操作仓库、构建、部署、建赛和排查。**凭据不写入本文件**，SSH 密码与管理员密码由用户在当前会话中提供。

## 1. 当前部署

| 项 | 值 |
|---|---|
| 访问地址 | `http://192.168.239.92`（内网 HTTP，未启用 TLS） |
| 平台状态 | 已初始化（`/api/setup/status` 返回 `needs_setup:false`） |
| 管理员用户名 | `decimo`（密码由用户提供） |
| SSH | `aurora@192.168.239.92`（密码由用户提供） |
| 部署目录 | `~/shrike/deploy`（只有 compose/Caddyfile/.env/override，无仓库 checkout） |
| Compose 项目 | `shrike` |
| 容器 | `shrike-platform-1`、`shrike-postgres-1`、`shrike-caddy-1` |
| 数据卷 | `shrike_shrike-pg`（数据库）、`shrike_shrike-uploads`（头像/上传） |
| 数据库 | PostgreSQL 16，仅 Compose 网络内可达；当前迁移版本 `8` |
| 宿主机 | Ubuntu 24.04 x86_64，Docker 29.x，12 核 / 15 GiB |
| 靶机端口池 | 宿主机 `20000–30000` |

远程 Docker **无法访问 Docker Hub**（拉取会超时），所以：

- 平台镜像必须在本机构建后传输；
- 所有靶机镜像必须提前 `docker load` 到远程。

## 2. 仓库与本地开发

仓库：`/home/decimo/awd_platform/shrike`，分支 `main`。

```bash
cd /home/decimo/awd_platform/shrike

# 后端
go build ./...
go vet ./...
gofmt -l internal cmd
# 本地测试库（不要指向远程库！测试会 TRUNCATE）
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./...

# 前端
pnpm -C web test
pnpm -C web build
pnpm -C web lint
```

> 不要对远程数据库跑 `go test`。`storetest.NewDB` 会清空 users/events/teams 等表。

关键文档：`docs/deploy.md`（部署）、`docs/audit-replay.md`、`docs/backup-restore.md`、`docs/loadtest.md`、`docs/rehearsal.md`。

## 3. 构建与部署

### 3.1 前置镜像

本机需要 `shrike:m2` 作为运行时基础镜像（alpine + shrike 用户 + `/data/uploads`）。检查：

```bash
docker images --format '{{.Repository}}:{{.Tag}}' | grep '^shrike:m2$'
```

如果缺失，在本机仓库根目录构建一次基础镜像（需要网络）：

```bash
cd /home/decimo/awd_platform/shrike
docker build -t shrike:m2 .
```

### 3.2 构建当前代码并传输

```bash
cd /home/decimo/awd_platform/shrike
pnpm -C web build

rm -rf /tmp/shrike-deploy && mkdir -p /tmp/shrike-deploy
CGO_ENABLED=0 go build -trimpath -o /tmp/shrike-deploy/platform ./cmd/server
printf 'FROM shrike:m2\nCOPY platform /platform\n' > /tmp/shrike-deploy/Dockerfile
docker build -q -t shrike-platform:latest /tmp/shrike-deploy

# SSH 需要密码认证；按当前环境使用 sshpass 或 SSH_ASKPASS
docker save shrike-platform:latest | gzip -1 | \
  ssh aurora@192.168.239.92 'gunzip | docker load'
```

### 3.3 重启平台

```bash
ssh aurora@192.168.239.92 \
  'cd ~/shrike/deploy && docker compose -p shrike \
     -f docker-compose.yml -f docker-compose.override.yml \
     up -d --no-build --force-recreate platform'
```

- `docker-compose.override.yml` 设置 `COOKIE_SECURE: "false"`，让 HTTP 下的会话 Cookie 可用。**启用 HTTPS 前不要删除它，否则登录成功但会话不生效。**
- 迁移在平台启动时自动执行；不需要手工跑 SQL。
- 不要用 `docker compose down -v`：会删除数据库与上传卷。
- 远程不要执行 `docker compose build`：镜像内 pnpm 拉取会卡住。

### 3.4 验证

```bash
curl -sS http://192.168.239.92/healthz
for p in admin admin/events admin/users play account/profile; do
  curl -sS -o /dev/null -w "$p=%{http_code}\n" "http://192.168.239.92/$p"
done

ssh aurora@192.168.239.92 'cd ~/shrike/deploy && \
  docker compose -p shrike -f docker-compose.yml -f docker-compose.override.yml ps && \
  docker compose -p shrike exec -T postgres psql -U shrike -d shrike \
    -c "select version, dirty from schema_migrations;" && \
  docker compose -p shrike exec -T platform /platform doctor'
```

期望：`healthz` 返回 `{"status":"ok"}`；页面 200；迁移 `8|f`；doctor 全部通过。

### 3.5 预加载靶机镜像

```bash
# 在本机（已有该镜像）执行
docker save nginx:alpine | gzip -1 | \
  ssh aurora@192.168.239.92 'gunzip | docker load'
```

镜像名必须与赛事「题目·靶机」里填写的 `image` 完全一致。

## 4. 管理端使用

登录 `http://192.168.239.92/login`，顶栏左侧是当前区域导航。

### 4.1 平台区 `/admin`

- 概览 `/admin`
- 赛事 `/admin/events`
- 用户 `/admin/users`：创建账号、禁用/启用、重置密码
- 审计 `/admin/audit`：全局审计，可按动作/赛事筛选

### 4.2 赛事工作区 `/admin/events/:id`

侧栏：概览 / 题目·靶机 / 参赛队伍 / Staff / 运维台 / 审计 / 导出 / 设置。

**建赛流程**

1. `/admin/events` → 新建赛事：名称、报名模式、回合时长、计分规则、Flag 格式、是否公开榜单。
2. 「题目·靶机」添加靶机：
   - `image`：**远程已预加载**的镜像名
   - `internal_port`：容器内服务端口（HTTP checker 通常是 80）
   - `flag_delivery=file`，`flag_file_path=/flag`
   - `checker_type=builtin_http`，`checker_config` 例如
     `{"url":"http://{host}:{port}/","method":"GET","expected_status":[200],"timeout_ms":2000}`
   - `attack_points`
3. 「参赛队伍」导入 CSV 或让选手自助报名后审核：
   ```csv
   team_name,affiliation,captain_username,member_usernames
   Blue,ACME,blue-captain,
   Red,ACME,red-captain,
   ```
   导入成功会**一次性**返回账号密码 CSV，务必立即保存。
4. 「Staff」添加赛事管理员/裁判（用户名必须已存在）。
5. 生命周期：预检 → 开放报名 → 待开赛 → 开始比赛；运行中可暂停/继续/结束；结束后归档。
6. 「运维台」：实例矩阵、provision/reconcile、单实例重置、回合与重算、加减分、告警、公告。
7. 「导出」：成绩/提交/审计 CSV。
8. 「审计」：本赛事审计。

**重要限制**

- 队伍导入/自助建队只允许在 `draft` 或 `registration` 状态；`ready/running/paused` 后名单冻结。
- **不支持中途增删队伍**：没有删除队伍接口；禁用账号只能阻止登录，不会移除队伍、分数或靶机。
- 结束赛事时，如果当前回合仍在运行，会立即结束并结算该回合；不要等它结算后再结束，否则会多结算一回合。
- 预检失败通常先看镜像是否在远程、端口/Checker 是否可达。

### 4.3 大屏

大屏地址：`http://192.168.239.92/screen?token=<screen_token>`。

取 token（管理员会话）：

```bash
curl -sS -c /tmp/shrike.jar -X POST http://192.168.239.92/api/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"decimo","password":"<管理员密码>"}' >/dev/null
curl -sS -b /tmp/shrike.jar http://192.168.239.92/api/admin/events/1 | jq -r .screen_token
```

### 4.4 选手端 `/play`

- 比赛 `/play`：查看靶机、提交 Flag、批量提交
- 我的队伍 `/play/team`：建队/邀请码加入、成员列表
- 实时榜单 `/play/scoreboard`

注册：`/register`（平台设置 `allow_public_signup` 默认 true；没有管理端开关，必要时用 SQL 改 `settings`）。

### 4.5 账号

- `/account/profile`：上传/移除头像（PNG/JPEG，≤2MB，边长 32–1024）
- `/account/password`：修改密码

## 5. 日常运维命令

```bash
SSH='ssh aurora@192.168.239.92'
COMPOSE='cd ~/shrike/deploy && docker compose -p shrike -f docker-compose.yml -f docker-compose.override.yml'

$SSH "$COMPOSE ps"
$SSH "$COMPOSE logs --tail 200 platform"
$SSH "$COMPOSE restart platform"
$SSH "$COMPOSE exec -T platform /platform doctor"
```

### 备份

```bash
# 数据库
ssh aurora@192.168.239.92 \
  'cd ~/shrike/deploy && docker compose -p shrike exec -T postgres \
     pg_dump -U shrike shrike | gzip > ~/shrike-db-$(date +%F-%H%M).sql.gz'

# 上传卷（头像等）
ssh aurora@192.168.239.92 \
  'docker run --rm -v shrike_shrike-uploads:/data -v ~:/backup alpine \
     tar czf /backup/shrike-uploads-$(date +%F-%H%M).tgz -C /data .'
```

恢复流程见 `docs/backup-restore.md`。

## 6. 排障

| 现象 | 先查 |
|---|---|
| 登录接口 200 但页面像没登录 | 是否 HTTP 且 Cookie 带 `Secure`；确认 override 里 `COOKIE_SECURE=false` |
| 页面 500 / 502 | `docker compose logs platform`；`/platform doctor` |
| 靶机预检失败 | 镜像是否已 load；`internal_port`、`PUBLIC_HOST`、Checker URL |
| 选手 SSH 后不能改服务 | 镜像是否满足 [靶机镜像契约](target-image-contract.md)；参考 `deploy/targets/awd-python/` |
| 容器创建失败 | 远程 Docker 能否拉镜像；端口池是否被占用 |
| 迁移失败 / dirty | `schema_migrations`；不要手工改版本，先查日志 |
| 大屏空白 | URL 是否带正确 `?token=`；token 是否属于该赛事 |
| 上传头像失败 | 文件类型/大小/边长；`UPLOAD_DIR` 卷权限 |

## 7. 已知边界

- 当前是 HTTP 内网部署，密码与会话不加密；对外使用前应配域名与 HTTPS，并去掉 `COOKIE_SECURE=false`。
- 远程 Docker 不能拉 Hub，所有靶机镜像必须预加载。
- 100 队 full 档 k6 压测尚未执行（需 16 核/32 GiB 参考机）；smoke 档与 M6 本机演练已通过。
- 不支持比赛中途增删队伍。
- 头像功能有少量未阻塞的加固项（上传中可点移除、缺失图片无 `onError` 回退等）。

## 8. Agent 操作规则

1. **不要**把密码、`.env`、私钥写入仓库或提交；凭据由用户在当前会话提供。
2. **不要**对远程数据库执行 `go test`、`TRUNCATE`、`DROP`、`DELETE` 等破坏性操作。
3. **不要** `docker compose down -v`，除非用户明确要求丢弃数据并确认。
4. 部署/重启属于有副作用操作：执行前确认用户意图；合并、推送、发布仍按项目规则征得同意。
5. 改代码后先跑第 2 节测试，再按第 3 节构建部署；部署后必须做 3.4 验证。
6. 不确定时先读 `docs/deploy.md`、`docs/backup-restore.md`、`docs/audit-replay.md`，或直接查平台日志。
