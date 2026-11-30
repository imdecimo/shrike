# k6 压测

前置：`TRUST_PROXY=true bash web/e2e/serve.sh`（fake 运行时、独立 `shrike_e2e` 库）；或使用独立测试主机。不要对生产库跑 full 档。

E2E 脚本默认连 `localhost:55432`；仓库默认的 `make db-up` 监听 5432，此时需导出 `E2E_ADMIN_DSN='postgres://shrike:shrike@localhost:5432/postgres?sslmode=disable' E2E_DATABASE_URL='postgres://shrike:shrike@localhost:5432/shrike_e2e?sslmode=disable'` 再执行上面的命令，或用 `POSTGRES_PORT=55432 make db-up`。

重跑必须换一个全新的 `serve.sh` 数据库：脚本会 DROP 并重建 `shrike_e2e`，否则已存在的队伍只返回空密码，setup 会直接报错退出。

```bash
# smoke（10 队）
docker run --rm -i --network host \
  -e BASE_URL=http://127.0.0.1:18080 -e SCALE=smoke \
  grafana/k6 run - < deploy/loadtest/k6.js

# full（100 队，16 核 32GB 参考机）
docker run --rm -i --network host \
  -e BASE_URL=http://127.0.0.1:18080 -e SCALE=full \
  grafana/k6 run - < deploy/loadtest/k6.js
```

`--network host` 只适用于 Linux；Docker Desktop（macOS/Windows）改用 `-e BASE_URL=http://host.docker.internal:18080` 并去掉 `--network host`。

阈值：`http_req_duration{scenario:submit,name:submit}`（不含每 VU 首次 argon2 登录）p95 < 200ms；`ws_snapshot_ms`（WS 连接+首帧快照）p95 < 500ms；`team logged in`、`rejected as not_found/duplicate/closed/limited`、`first frame is snapshot`、`ws connected` 四个检查项的 rate 均需 > 0.99；脚本保证各路径都记录样本（提交迭代总会运行 `team logged in`，WS 首帧缺失/连接异常也会记录 5 秒样本与失败检查），k6 不会因样本为空自动判失败。阈值失败时 k6 退出码非零。

k6 默认每轮迭代重置 VU 的 cookie jar；脚本设置了 `noCookiesReset: true`，否则缓存的登录会话在第二轮就会失效（提交全部 401）。

提交场景使用“格式正确但不存在的 Flag”，覆盖鉴权/限流/哈希查找路径；有效 Flag 的计分与广播由 E2E 与单元测试覆盖。

结果与基线记录（环境、命令、benchmark/smoke 数据、full 档待填项）见 [`docs/loadtest.md`](../../docs/loadtest.md)。
