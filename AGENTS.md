# AGENTS.md — Shrike

Shrike 是一个 Go + React 的 AWD CTF 赛事平台。接手本项目时，先读：

- `docs/agent-operator-guide.md`：**当前部署、构建、建赛、运维、排障的完整手册**（下一个 agent 从这里开始）。
- `docs/superpowers/specs/` 与 `docs/superpowers/plans/`：设计与实施历史。
- `docs/deploy.md`、`docs/backup-restore.md`、`docs/audit-replay.md`、`docs/loadtest.md`、`docs/rehearsal.md`。

## 常用命令

```bash
cd /home/decimo/awd_platform/shrike

go build ./...
go vet ./...
gofmt -l internal cmd
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./...

pnpm -C web test
pnpm -C web build
pnpm -C web lint
```

- `storetest.NewDB` 会 TRUNCATE 测试库；**不要**把 `TEST_DATABASE_URL` 指到远程/生产库。
- 前端测试用 Vitest，E2E 用 Playwright（`web/e2e/`）；k6 在 `deploy/loadtest/`。

## 当前部署

- 地址：`http://192.168.239.92`（内网 HTTP）。
- SSH：`aurora@192.168.239.92`；compose 项目 `shrike`，目录 `~/shrike/deploy`。
- 凭据（SSH 密码、管理员密码）由用户在当前会话提供，**不要写入仓库、日志或提交**。
- 平台镜像必须在本地构建后 `docker save | ssh docker load`；远程 Docker 无法拉 Hub，靶机镜像必须预加载。
- 构建/部署/验证步骤见 `docs/agent-operator-guide.md` 第 3 节。

## 安全与操作规则

1. 不提交 `.env`、密码、私钥或生成的 `internal/webui/dist`。
2. 不对远程数据库跑测试、TRUNCATE、DROP、DELETE 等破坏性操作。
3. 不执行 `docker compose down -v`，除非用户明确确认丢弃数据。
4. 部署/重启是有副作用操作；合并、推送、发布按项目规则征得用户同意。
5. 改代码后先跑测试，再构建部署，部署后做健康检查与 `doctor`。
6. 当前是 HTTP + `COOKIE_SECURE=false`；启用 HTTPS 前不要移除该 override。
