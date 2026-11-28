# AWD Arena

现代化 AWD CTF 赛事平台（开发中，当前为 M0 基础与认证）。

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
set -a && . ./.env && set +a
make api
# 另一个终端：先装前端依赖（首次或 package.json 变化后），再起 Vite
pnpm -C web install
make web
```

打开 `http://localhost:5173/setup` 完成初始化，然后登录 `/login`。

## 检查

```bash
make ci
```

`make ci` 依次执行 generate → lint → test → build。它不会设置 `TEST_DATABASE_URL`，因此未导出该变量时数据库相关测试会跳过而不是失败；要连上真实数据库跑一遍：

```bash
make test-db TEST_DATABASE_URL='postgres://arena:arena@localhost:5432/arena?sslmode=disable'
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

平台容器挂载了宿主机的 `/var/run/docker.sock`，供 M2 的目标编排使用（M0 尚未调用，只有 `doctor` 检查它存在）。这等价于宿主机 root 权限：能借助平台容器执行任意操作的人即可接管宿主机。

- 只把平台部署在**专用宿主机**上，不要与其它业务混部；
- 用防火墙或内网入口限制谁能访问平台，不要把管理界面直接暴露到公网；
- 不要给平台容器追加其它宿主机权限（privileged、额外挂载等）；
- M2 将改用 Docker socket proxy，只开放必需 API，替代直接挂载。

设计文档见 `docs/superpowers/specs/`，实施计划见 `docs/superpowers/plans/`。
