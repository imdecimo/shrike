# 压测与验收 5

## 环境

- 本记录机：Intel i5-1335U，12 逻辑核，15 GiB 内存，PostgreSQL 同机（Docker，端口 55432）。下表基线数字全部来自这台机器。
- 参考机（full 档）：16 核 32GB，PostgreSQL 同机。本次执行时没有该规格的主机，full 档记录保持待填。
- 服务：`TRUST_PROXY=true bash web/e2e/serve.sh`（fake 运行时、独立 `shrike_e2e` 库），或独立测试主机上的等价配置。`TRUST_PROXY=true` 让每个 VU 的 `X-Forwarded-For` 生效，否则登录限流和 WS 连接预算会按同一个客户端 IP 计算。
- 客户端：k6 v2.4.0（`docker run --rm grafana/k6 version`）。
- 不要对生产库/生产服务跑 full 档。

前置：E2E 脚本覆盖 `E2E_ADMIN_DSN` / `E2E_DATABASE_URL`，默认连 `localhost:55432`；若用仓库默认的 `make db-up`（5432），先导出：

```bash
E2E_ADMIN_DSN='postgres://shrike:shrike@localhost:5432/postgres?sslmode=disable' \
E2E_DATABASE_URL='postgres://shrike:shrike@localhost:5432/shrike_e2e?sslmode=disable' \
bash web/e2e/serve.sh
```

也可用 `POSTGRES_PORT=55432 make db-up` 让开发实例监听 55432。

## 档位

| 档位 | 队伍 | 场景 |
|---|---|---|
| smoke | 10 | 提交 + 10 路 WS，1 分钟 |
| full | 100 | 提交 + 10 路 WS，1 分钟 |

## 命令

启动服务（每次重跑都重建 `shrike_e2e`；脚本的 setup 需要新建队伍，旧库会因队伍已存在而直接报错退出）：

```bash
TRUST_PROXY=true bash web/e2e/serve.sh > /tmp/serve.log 2>&1 &
SERVER_PID=$!
# serve.sh 会先重建库并构建前端，可能需要 1-2 分钟
for i in $(seq 1 120); do
  curl -fsS http://127.0.0.1:18080/healthz >/dev/null && break
  sleep 1
done
```

跑 smoke（full 把 `SCALE` 换成 `full` 并在 16 核 32GB 参考机上执行）：

```bash
docker run --rm -i --network host \
  -e BASE_URL=http://127.0.0.1:18080 -e SCALE=smoke \
  grafana/k6 run - < deploy/loadtest/k6.js
```

清理：

```bash
kill $SERVER_PID; wait $SERVER_PID 2>/dev/null || true
pkill -f 'cmd/server' 2>/dev/null || true
```

`--network host` 只适用于 Linux；Docker Desktop（macOS/Windows）改用 `-e BASE_URL=http://host.docker.internal:18080` 并去掉 `--network host`。

k6 默认每轮迭代都会重置 VU 的 cookie jar，而提交场景只在首轮登录并缓存 CSRF，所以脚本设置了 `noCookiesReset: true`；去掉它会让第二轮起的所有提交变成 401。

## 阈值

- `http_req_duration{scenario:submit,name:submit}` p95 < 200ms。
- `ws_snapshot_ms` p95 < 500ms（连接 + 首帧）。
- 检查率门槛（脚本退出码的组成部分）：`team logged in`、`rejected as not_found/duplicate/closed/limited`、`first frame is snapshot`、`ws connected` 均 rate > 0.99。k6 对没有样本的指标不会自动判失败，所以门槛依赖每条路径都留下样本：提交每轮都执行 `team logged in`；`ws.connect` 抛异常时补记一次 5000ms 的 `ws_snapshot_ms` 样本，并把 `first frame is snapshot` 与 `ws connected` 判为失败。

## 已知限制

- 提交场景使用“格式正确但不存在”的 Flag，验证鉴权、限流、哈希查找与拒绝路径；有效 Flag 的计分与广播由 E2E、单测和 hub 基准覆盖。
- `ws_snapshot_ms` 是连接+快照延迟，不等于广播端到端延迟；广播分发基线见下表。
- smoke 里 `http_req_failed` 约为 77%（100/130）：被拒的提交按设计返回 4xx，不是故障；判定以阈值和检查率为准。
- 提交 VU 用 `(__VU-1) % 队伍数` 选队伍，而 k6 的 VU id 跨场景分配，所以 10 个提交 VU 不一定正好覆盖 10 个队（本次 smoke 有 3 个队各分到 2 个 VU，另外 3 个队没有提交流量）；阈值判定不受影响。
- 基线机是 12 核 15 GiB 的开发机（i5-1335U），与 16 核 32GB 参考机不可直接对比。

## 基线（本机开发环境）

| 项目 | 结果 | 日期 |
|---|---|---|
| `BenchmarkHubPublishFanout`（100 订阅者） | ≈10.7 µs/op（10706 ns/op，5382 B/op，1 allocs/op；三次 10300–11398 ns/op） | 2026-11-30 |
| smoke 提交 p95 | 14.65ms | 2026-11-30 |
| smoke WS 快照 p95 | 12ms | 2026-11-30 |

### smoke 明细（k6 v2.4.0，退出码 0）

| 项目 | 数值 |
|---|---|
| `http_req_duration{scenario:submit,name:submit}` p95 | 14.65ms |
| `ws_snapshot_ms` p95 | 12ms |
| `team logged in` / `rejected as …` / `first frame is snapshot` / `ws connected` | 均 100%（1400/1400 checks） |
| 迭代数 | 700（提交 100 + WS 600） |

基准命令（`ns/op` 已填入上表）：

```bash
go test ./internal/realtime -run '^$' -bench BenchmarkHubPublishFanout -benchtime=2s
```

## full 档记录（16 核 32GB）

| 项目 | 结果 | 日期 |
|---|---|---|
| 提交 p95 | 待填 | 待填 |
| WS 快照 p95 | 待填 | 待填 |
| 错误率 | 待填 | 待填 |

## 验收 5 判定

- 提交 p95 < 200ms 且 WS 快照 p95 < 500ms → 通过。
- 任一阈值失败：记录瓶颈（DB 连接、CPU、限流），修复后重跑；不得放宽阈值。
- 当前状态：smoke 通过（提交 p95 14.65ms < 200ms，WS 快照 p95 12ms < 500ms，四项检查率 100%）；full 档待 16 核 32GB 主机。
