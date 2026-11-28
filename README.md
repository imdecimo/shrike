# AWD Arena

现代化 AWD CTF 赛事平台（开发中，当前为 M0 基础与认证）。

## 环境要求

Go 1.23+、Node.js 22+、pnpm 9+、PostgreSQL 16（本地由 Compose 提供）。

## 本地开发

```bash
docker compose -f deploy/docker-compose.dev.yml up -d
cp .env.example .env
# 修改 SECRET_KEY 与 ADMIN_BOOTSTRAP_TOKEN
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

设计文档见 `docs/superpowers/specs/`，实施计划见 `docs/superpowers/plans/`。
