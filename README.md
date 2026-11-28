# AWD Arena

现代化 AWD CTF 赛事平台（开发中，当前为 M0 基础与认证）。

## 本地开发

```bash
docker compose -f deploy/docker-compose.dev.yml up -d
cp .env.example .env
# 修改 SECRET_KEY 与 ADMIN_BOOTSTRAP_TOKEN
set -a && . ./.env && set +a
make api
# 另一个终端
make web
```

打开 `http://localhost:5173/setup` 完成初始化，然后登录 `/login`。

## 检查

```bash
make ci
make smoke
```

设计文档见 `docs/superpowers/specs/`，实施计划见 `docs/superpowers/plans/`。
