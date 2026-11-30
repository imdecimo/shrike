# 部署与容量

单机 Docker Compose 部署（`deploy/docker-compose.yml`）的拓扑、配置、升级、容量与运维检查。备份恢复见 [backup-restore.md](backup-restore.md)。

## 拓扑

```
选手 / 观众 ── 80,443 ──> caddy ──> platform:8080 ──> postgres:5432
                                       │
                                       └─ /var/run/docker.sock ──> 靶机容器（宿主机端口 20000–30000）
```

| 服务 | 作用 | 数据 |
|---|---|---|
| `postgres` | PostgreSQL 16（`postgres:16-alpine`），不发布宿主机端口，只在 Compose 内部网络可达 | 卷 `shrike-pg`（`/var/lib/postgresql/data`） |
| `platform` | Shrike 服务本身（`build: ..`，仓库根的 `Dockerfile`） | 卷 `shrike-uploads`（`/data/uploads`）；只读挂载 `../checkers` 到 `/checkers`；挂载宿主机 `/var/run/docker.sock` |
| `caddy` | TLS 终止与反向代理，配置来自挂载的 `deploy/Caddyfile` | 卷 `caddy-data`（证书）、`caddy-config` |

- 只有 `caddy` 发布端口（`80:80`、`443:443`）；`platform:8080` 与 `postgres:5432` 只在 Compose 内部网络可达。
- 靶机容器由平台通过 `docker.sock` 直接创建，并把容器端口发布到宿主机端口池（见“端口与防火墙”），选手不经过 Caddy。
- 三个服务都是 `restart: unless-stopped`；`caddy` 等 `platform` 健康后才启动，`platform` 等 `postgres` 健康后才启动。
- `docker compose down` 保留上述卷；`docker compose down -v` 会删除数据库与上传目录，仅用于确认要丢弃数据的场合。
- `deploy/docker-compose.dev.yml` 只用于本地开发，不要用于生产。

## 环境变量

Compose 从 `deploy/.env` 读取变量（模板是 `deploy/.env.example`；仓库根的 `.env.example` 是本地开发模板，`APP_ENV=development`、`PUBLIC_BASE_URL=http://localhost:5173`，不要用于生产）。最少需要：

| 变量 | 说明 |
|---|---|
| `PUBLIC_BASE_URL` | 外部访问地址，绝对 URL，如 `https://ctf.example.com`；应与 `PUBLIC_DOMAIN` 一致 |
| `PUBLIC_DOMAIN` | Caddy 的站点地址，如 `ctf.example.com`；不填时回退 `localhost` |
| `PUBLIC_HOST` | 靶机对外主机名或 IP（选手与 Checker 通过 `PUBLIC_HOST:端口` 访问靶机）；不填时依次回退 `PUBLIC_DOMAIN`、`localhost` |
| `SECRET_KEY` | 至少 32 字节随机值（`openssl rand -base64 32`）；占位符或过短会拒绝启动。它同时派生 Flag 加密密钥，**有数据后不可更改** |
| `POSTGRES_PASSWORD` | 数据库密码（`openssl rand -hex 24`）；会原样拼进 `DATABASE_URL`，必须 URL-safe（不含 `@ : / ? #`） |
| `ADMIN_BOOTSTRAP_TOKEN` | 首次 `/setup` 的一次性令牌（`openssl rand -hex 32`）；初始化完成后从 `deploy/.env` 删除 |
| `DOCKER_GID` | 宿主机 `/var/run/docker.sock` 的组 ID（`stat -c '%g' /var/run/docker.sock`），默认 `999` |
| `PORT_RANGE_START` / `PORT_RANGE_END` | 靶机宿主端口池，默认 `20000`–`30000` |
| `TZ` | 默认 `Asia/Shanghai` |
| `COOKIE_SECURE` | 会话 Cookie 的 Secure 标志；生产默认 `true`，开发默认 `false`。仅在可信内网用纯 HTTP 访问时设为 `false`（否则浏览器会丢弃 Secure Cookie，表现为登录成功但会话不生效） |

并发与超时（都有默认值，通常不用改）：`WORKER_CONCURRENCY`（默认 4，1–32）、`GAMEBOX_CONCURRENCY`（默认 4，1–32）、`CHECK_WORKER_CONCURRENCY`（默认 16，1–64）、`SETTLE_TIMEOUT_SECONDS`（默认 60，5–600）。

Compose 里固定、不从 `.env` 读取的项：`APP_ENV=production`、`HTTP_ADDR=:8080`、`CHECKER_DIR=/checkers`、`UPLOAD_DIR=/data/uploads`、`TRUST_PROXY=true`（只信任 Caddy 追加的 `X-Forwarded-For` 最右一跳）。`GAMEBOX_RUNTIME` 未在 Compose 中注入，平台默认 `docker`；`fake` 只用于 E2E/压测，`APP_ENV=production` 时拒绝启动。`LOG_LEVEL` 默认 `info`，Compose 没有注入；需要调试时在 `platform.environment` 里加一行 `LOG_LEVEL: debug` 再 `up -d`。

## 首次启动

```bash
cd /srv/shrike          # 仓库根目录；下文都用相对此处的路径
cp deploy/.env.example deploy/.env
openssl rand -hex 24     # 填 POSTGRES_PASSWORD
openssl rand -base64 32  # 填 SECRET_KEY
openssl rand -hex 32     # 填 ADMIN_BOOTSTRAP_TOKEN
# 再填 PUBLIC_DOMAIN 与 PUBLIC_BASE_URL，例如 ctf.example.com 与 https://ctf.example.com
export DOCKER_GID=$(stat -c '%g' /var/run/docker.sock)   # shell 变量优先于 deploy/.env
docker compose -f deploy/docker-compose.yml up -d --build
sleep 15                                              # 或反复执行 ps，等 platform 显示 (healthy)
docker compose -f deploy/docker-compose.yml ps
docker compose -f deploy/docker-compose.yml exec platform /platform doctor
```

打开 `https://<PUBLIC_DOMAIN>/setup`，用 `ADMIN_BOOTSTRAP_TOKEN` 创建第一个平台管理员；创建成功后该入口关闭。随后把令牌从 `deploy/.env` 删除，再 `docker compose -f deploy/docker-compose.yml up -d` 让平台以空令牌重启（已有管理员时空令牌是允许的）。

- 平台的数据库迁移在启动时自动执行；迁移失败进程直接退出，容器不会 healthy。
- `platform` 启动时会 `Ping` Docker，失败同样退出——`DOCKER_GID` 填错的表现就是容器反复重启，日志里是 `docker engine unavailable`。
- 首次启动后至少留一个平台管理员；没有管理员且 `ADMIN_BOOTSTRAP_TOKEN` 为空时进程拒绝启动。

## TLS 与域名

`deploy/Caddyfile` 只有一个站点，地址是 `{$PUBLIC_DOMAIN:localhost}`，反代到 `platform:8080`，并用 gzip 压缩。

- **域名**：把 A/AAAA 记录指向宿主机，放行 80/443 后 Caddy 自动申请并续期公共 ACME CA 证书（HTTP-01 / TLS-ALPN）；证书存在 `caddy-data` 卷，重建容器不丢，卷丢失可重新签发。
- **localhost**：Caddy 用内置 CA 签发本地证书，仍走 HTTPS，浏览器会提示不受信任，适合一次性演练。
- **纯 IP**：Caddy 不会为 IP 申请证书，默认按 HTTP（80）提供服务；此时 `PUBLIC_BASE_URL` 要写成 `http://<IP>`，并清楚这意味着管理流量不加密。要在有域名的环境强制走 HTTP，需要自行在 `deploy/Caddyfile` 里把站点地址改成 `http://...`——默认配置不做这个降级。
- Caddy 会剥掉客户端自带的 `X-Real-IP` 与 `True-Client-IP`；平台在任何配置下都不采信这两个头。

## Docker socket 风险

平台容器挂载了宿主机 `/var/run/docker.sock`，等价于宿主机 root：能借平台容器的身份执行任意 Docker 操作的人，就能接管宿主机。

- 只部署在**专用宿主机**上，不要与其他业务混部；出问题时可整机重装。
- 平台 `platform_admin` 账号、能访问 `/admin` 的人、以及 `checkers/` 里的脚本，都应视为“可接触宿主机 root”。脚本 Checker 在平台容器内以进程组方式执行，同样能碰到 `docker.sock`，只放可信脚本。
- 用防火墙或内网入口限制管理端访问，不要把 `/admin` 直接暴露到公网。
- 不要给平台容器追加 `privileged`、额外宿主目录挂载等权限；靶机容器本身是非特权、`CapDrop: ALL`、`no-new-privileges`，但 `docker.sock` 仍是主要风险面。
- 后续评估 rootless Docker 或 Docker socket proxy（只开放创建/删除/查询容器所需 API）来收敛权限；v1 只覆盖 `group_add` 方案。

平台进程以 UID 10001 运行，靠 Compose 的 `group_add: ["${DOCKER_GID:-999}"]` 获得 socket 访问权限，这就是 `DOCKER_GID` 必须与 `stat -c '%g' /var/run/docker.sock` 一致的原因。

## 端口与防火墙

- 入口只放行 80/443（Caddy）。`5432` 与 `8080` 不要对外开放。
- 每个运行中的靶机容器占用一个宿主端口，从 `PORT_RANGE_START..PORT_RANGE_END` 事务性分配，回收后再复用；选手与 Checker 直连 `PUBLIC_HOST:<端口>`，所以防火墙必须对选手网段放行这段 TCP 端口。
- 默认端口池是 `20000`–`30000`，共 10001 个端口；至少需要 `队伍数 × 启用靶机数 × 1.2`。50 队 × 3 靶机 = 150 个端口，绰绰有余；若缩小范围，先确认够用。
- 端口池耗尽时新实例分配失败，`platform doctor` 的 `port pool` 项会失败（它只在耗尽时报错，不打印剩余数量；剩余量 = 池大小 − `port_allocations` 中落在池内的行数，可查库核对）。
- 若主机本身还有别的服务，避开与端口池重叠的范围，或把池整体挪到高位区间。

## 升级

```bash
cd /srv/shrike
# 先备份（见 backup-restore.md）
COMPOSE_FILE=deploy/docker-compose.yml BACKUP_DIR=/srv/shrike/backups deploy/backup.sh
git pull
docker compose -f deploy/docker-compose.yml build platform
docker compose -f deploy/docker-compose.yml up -d
docker compose -f deploy/docker-compose.yml exec platform /platform doctor
```

- 迁移在平台启动时执行；`doctor` 的 `migrations` 项要求数据库版本等于程序内嵌版本且不是 dirty，落后、dirty 或数据库版本高于程序都会 FAIL。
- **不支持降级**：程序版本低于数据库版本时启动被拒绝。回滚只能恢复升级前的备份（[backup-restore.md](backup-restore.md)）。
- 部署按单实例假设：进程内任务队列、实时 hub 与赛事锁都不跨进程。不要对 `platform` 扩副本；升级是“重建这一个容器”，会有短暂停机。
- 建议在赛事间隙升级。重启后内存态（实时事件序列、环形缓冲）清空，前端与选手端会自动重连并重新拿快照；启动时会把遗留的 `running` 任务当作孤儿重新入队。
- `postgres` 与 `caddy` 不必随每次升级重建；`docker compose up -d` 只会重建有变化的服务。

## 日志

- 平台用 `slog` 输出 JSON 到 stdout：`docker compose -f deploy/docker-compose.yml logs -f --tail=200 platform`；排查指定时间段用 `--since 30m`。
- 回合相关日志带 `event_id`、`round_id`；靶机（gamebox）任务日志带 `event_id`（部分只带 `gamebox_id`）；worker 调度日志两者都没有。Flag 明文不写日志。
- `postgres` / `caddy` 日志同样用 `logs <service>` 查看。
- Docker 默认的 `json-file` 日志驱动没有大小上限，长赛事后可能占满磁盘。在宿主机 `/etc/docker/daemon.json` 配置 `log-opts`（如 `max-size: 100m`、`max-file: 5`）轮转，或在 Compose 里给服务加 `logging` 选项。磁盘剩余低于 500MB 时 `doctor` 的 `disk space` 项会失败。

## 健康检查

| 服务 | 检查 | 参数 |
|---|---|---|
| `platform` | `["CMD", "/platform", "healthcheck"]`：在容器内 `GET /readyz` | 每 10s，超时 5s，连续 5 次失败判 unhealthy，启动宽限 10s |
| `postgres` | `pg_isready -U shrike -d shrike` | 每 5s，超时 3s，20 次重试 |

- `caddy` 配置了 `depends_on: platform: condition: service_healthy`，平台不健康时 Caddy 不启动；已经启动后平台掉线，Caddy 返回 502。
- `/readyz` 只检查数据库连通性（失败返回 503 `db_unavailable`）；`/healthz` 是无依赖的存活探针。Docker 只在平台启动时 Ping 一次，运行中 Docker 掉线不会让 `/readyz` 失败，需要用 `doctor` 的 `docker` 项确认。
- `docker compose -f deploy/docker-compose.yml ps` 能看到 `(healthy)`；容器反复重启时先看 `logs platform` 的启动错误（配置、迁移、Docker 三类最常见）。

## 容量估算

按靶机配置的 `cpu_limit` / `memory_mb` 求和，再留 20% 余量；平台进程与 Postgres 本身按约 2 核 / 4GB 计。下表是轻量镜像（单靶机内存上限约 80–100MB）的经验值，并且**假设 `memory_mb` 已调到 80–100MB 左右**：靶机默认 `memory_mb` 是 **512**，按默认值 150 个靶机就是 75GB 内存，8 核 16GB 与 16 核 32GB 两档都放不下。沿用默认值时必须按 512MB/靶机重算队伍数，或者先做镜像瘦身再调低 `memory_mb`。

| 宿主机 | 队伍 × 靶机 | 说明 |
|---|---|---|
| 8 核 16GB | ~50 × 3（150 个靶机） | 预留平台 2 核/4GB 后剩约 6 核/12GB，每靶机预算约 0.04 核 / 80MB；对应 `memory_mb≈80` |
| 16 核 32GB | ~100 × 3（300 个靶机） | 剩余约 14 核/28GB，每靶机预算约 0.05 核 / 95MB；接近单机上限，需压测确认 |

CPU limit 允许超卖（突发时才争抢），内存不能——表里的内存预算是硬约束：`memory_mb` 配得比这大，队伍数就要按比例减少。更稳的做法是先算再压：

1. 单靶机资源 = 赛事里每个靶机配置的 `cpu_limit` 与 `memory_mb`。
2. 靶机总量 = 队伍数 × 启用靶机数；CPU 按 `cpu_limit` 之和，内存按 `memory_mb` 之和。
3. 加平台与 Postgres 的 2 核 / 4GB，再留 20% 余量；容器写层、镜像与上传目录另算磁盘（镜像按去重后的份数算，不按队伍数）。
4. 端口池 ≥ 队伍数 × 靶机数 × 1.2，且不超过 `PORT_RANGE_END - PORT_RANGE_START + 1`。
5. 按上述配置做一次演练赛，观察 `docker stats`、平台日志与 `doctor` 的 `disk space`/`port pool`。

超过单机容量时需要拆分多主机——这不在 v1 范围（进程内 hub、赛事锁、任务队列都是单实例假设）。

## 自检

`platform doctor` 依次检查九项：

| 项 | 含义 |
|---|---|
| `config` | 配置能加载并通过校验（否则进程根本起不来） |
| `database` | `DATABASE_URL` 可连接且 `Ping` 成功 |
| `migrations` | `schema_migrations` 版本等于程序内嵌版本，且 `dirty = false` |
| `checker directory` | `CHECKER_DIR` 存在且是目录 |
| `port range` | `1024 <= START < END <= 65535` |
| `docker` | Docker 可 `Ping`，版本 ≥ 24 |
| `port pool` | 端口池未耗尽（按 `port_allocations` 统计） |
| `disk space` | 检查上传目录所在磁盘剩余 ≥ 500MB（未配置 `UPLOAD_DIR` 时回退当前目录） |
| `backup directory` | `BACKUP_DIR` 非空时检查该目录（或其父目录）可写；未设置时打印 `[ OK ]` 但实际跳过 |

部署后与每次升级后各跑一次；平常可每天跑一次。在容器内运行就是上文的 `exec platform /platform doctor`。

备份目录在宿主机上（compose 没有把 `BACKUP_DIR` 挂进容器），容器内的 `backup directory` 一行在 `BACKUP_DIR` 未设置时会打印 `[ OK ]`，但那只是跳过，并不证明宿主机的备份路径可用。想在宿主机上检查它：

```bash
cd /srv/shrike
set -a; . deploy/.env; set +a
export DATABASE_URL="postgres://shrike:${POSTGRES_PASSWORD}@127.0.0.1:5432/shrike?sslmode=disable"
BACKUP_DIR=/srv/shrike/backups make doctor   # 或用已构建的 ./bin/platform doctor
```

宿主机进程连不到容器网络里的 `postgres`（5432 未发布），`database`、`migrations`、`port pool` 会失败，此时只把 `backup directory` 一行当作结论。想一次拿到全部通过的结果，栈已经起来的前提下，把备份目录挂进一次性容器再跑（`--no-deps` 不会替你启动 postgres）：

```bash
docker compose -f deploy/docker-compose.yml run --rm --no-deps \
  -v /srv/shrike/backups:/backup -e BACKUP_DIR=/backup \
  platform doctor
```

## 备份

备份脚本 `deploy/backup.sh` 从宿主机执行，写到 `BACKUP_DIR`（默认 `./backups`），产物、恢复流程与定时任务见 [backup-restore.md](backup-restore.md)。`SECRET_KEY` 必须与备份一起异地保存：换了密钥，备份里的 Flag 密文就解不开。
