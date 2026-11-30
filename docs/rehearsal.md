# 演练赛手册（M6）

目标：用 10 队 × 2 靶机 × 3 回合验证验收标准 1–4。使用 `deploy/docker-compose.yml` 与真实 Docker，fake 运行时只用于 E2E/压测。部署前提（主机、端口池、防火墙、TLS）见 `docs/deploy.md`。

## 准备

1. 专用主机，Docker 24+，16GB 内存，`/var/run/docker.sock` 可用。
2. 准备 10 支队伍的 CSV（`team_name,affiliation,captain_username,member_usernames`）与两个靶机镜像（轻量、能读取 `/flag`）。
3. 在赛事里添加 2 个靶机，每个靶机至少配好：`internal_port`（容器内服务端口）、`flag_file_path`（容器内绝对路径，如 `/flag`）、`checker_type` 与 `checker_path`（`script` 类型，脚本放在仓库 `checkers/`），或 `builtin_http` 的 `checker_config`（URL 必须含 `{host}`/`{port}` 占位符）。预检会拉起临时容器并实际运行 Checker，`<靶机>:check` 项必须为 `ok`；Checker 不通时，验收 2 的防守分没有意义。
4. `cp deploy/.env.example deploy/.env`，设置 `PUBLIC_BASE_URL`、`PUBLIC_DOMAIN`、`PUBLIC_HOST`、`SECRET_KEY`、`POSTGRES_PASSWORD`、`ADMIN_BOOTSTRAP_TOKEN`、`DOCKER_GID`。
   - `PUBLIC_DOMAIN` 是 Caddy 的站点地址（`{$PUBLIC_DOMAIN:localhost}`）；`.env.example` 预填的 `ctf.example.com` 若保持不改，`/setup` 在演练主机上不可达，必须改成演练主机域名/IP。
   - `DOCKER_GID` 用 `stat -c '%g' /var/run/docker.sock` 获取；与 Compose 的 `group_add` 不一致时平台会以 `docker engine unavailable` 反复崩溃。
5. 首次部署先构建镜像（构建时间不计入开赛耗时）：`docker compose -f deploy/docker-compose.yml up -d --build`，确认 `docker compose -f deploy/docker-compose.yml exec platform /platform doctor` 全绿。之后的开赛计时从 `up -d` 或 `restart platform` 开始。

## 验收 1：10 分钟可开赛

计时口径：镜像构建不计入；先按准备第 5 步完成一次 `up -d --build`，再从 `up -d`（或 `restart platform`）到「开始比赛」计时。

```bash
date +%T
# 打开 /setup 建管理员；创建赛事（回合时长 round_duration_seconds 取 60–1800 秒，
# 默认 300；演练可设 120–180 秒，3 回合约 6–9 分钟）；添加 2 个靶机；导入 10 队；
# 预检 → 进入待开赛 → 开始比赛
date +%T
```

判定：从 `up -d` 到比赛开始 ≤ 10 分钟；靶机全部 `running`。

回合数控制：赛事处于 running 时，每回合结算后自动接续下一回合。要恰好得到 3 个回合，必须在第 3 回合**仍处于 running（含已暂停、未结算）时**点「结束」（`finish`）：`FinishTx` 会立即结束并结算第 3 回合，此时事件状态已是 finished，结算事务不会再创建第 4 回合。暂停不改变回合状态，只设置 `paused_at`（`internal/store/queries/rounds.sql:57-59`），所以暂停中的第 3 回合同样适用。

**不要等第 3 回合结算后再点「结束」**：第 3 回合的结算事务会在事件仍为 running 时创建并启动第 4 回合（`internal/round/settle.go:99-134`，`CreateRound` 在 122 行），之后点「结束」会把第 4 回合也结算掉（`internal/round/lifecycle.go:123-145` 找到 running 回合并入队结算），最终得到 4 个回合，验收 2 的「3 回合」就不成立。

## 验收 2：3 回合分数正确

每个队既攻击也防守，分数按 `team_name` 记录；下面用 CSV 第一行的「1 号队」与第二行的「2 号队」举例。

- 每回合记录：1 号队/2 号队（以及其余各队）的防守分、对其它队的攻击分、调整分、累计分。
- 「导出成绩」只输出每队**最新一条**快照（`internal/httpapi/export.go:74` → `ListLatestSnapshots`，`DISTINCT ON (s.team_id) ... ORDER BY r.seq DESC`，CSV 无回合列），因此它**不能**用来核对 3 个回合的历史。二选一：
  - 每回合结算后立刻导出一次成绩 CSV，与当回合手工表核对（此时「最新」就是该回合）；
  - 或按 `round_id`/`seq` 直接查 `score_snapshots`，一次导出 3 回合全量：

```bash
docker compose -f deploy/docker-compose.yml exec postgres psql -U shrike -d shrike -c "
SELECT r.seq, t.name, s.attack_points, s.defense_points,
       s.adjustment_points, s.round_total, s.cumulative_total
FROM score_snapshots s
JOIN rounds r ON r.id = s.round_id
JOIN teams t ON t.id = s.team_id
WHERE r.event_id = <赛事ID>
ORDER BY r.seq, s.rank, t.name;"
```

- 判定：10 队 × 2 靶机 × 3 回合全部一致；无重复计分（每回合每队至多一条快照，累计分逐回合衔接）。

## 验收 3：手动 kill 一个靶机

```bash
# 靶机容器带 awd.event/awd.team/awd.target 标签，名字形如
# awd-evt-<eventID>-t<teamID>-tg<targetID>（均为数字 ID）；平台自身容器没有这些标签。
# 用 -a 才能看到已退出（Exited）的容器。
docker ps -a --filter label=awd.event \
  --format '{{.ID}} {{.Names}} team={{.Label "awd.team"}} target={{.Label "awd.target"}}'
docker kill <1 号队-web 容器ID>
docker ps -a --filter label=awd.event   # 该容器应显示为 Exited（不会消失）
```

- 等待下一回合结算；1 号队该靶机防守分为 0（若 `down_penalty>0` 再扣分）。
- 容器**不自动复活**；裁判在运维台「实例矩阵」对该格重置后恢复 `running`。
- 重置会重新创建容器，发布端口可能变化（接口返回 `port_changed: true`，`host_port` 以返回值为准）；选手原先的靶机端口可能失效，需要按新端口访问。
- 判定：分数与容器状态都符合上述行为，重置后端口变化有记录。

## 验收 4：回合中重启平台

重启前先留存对照数据：当前回合 `seq`/状态、各队 `cumulative_total`（用验收 2 的 psql 或「导出成绩」），以及 `docker ps -a --filter label=awd.event` 的容器状态。这项演练安排在第 3 回合仍 running 时（即上面「结束」之前）做，否则回合已结算，就观察不到「回合中重启」。

```bash
docker compose -f deploy/docker-compose.yml restart platform
```

- 回合只结算一次；重算/快照无重复加分。
- 容器状态与 DB 一致（运维台矩阵与重启后 `docker ps -a` 对照）。
- 判定：分数、回合状态、容器状态三者在重启前后一致（以重启前留存的对照数据逐项比较）。

## 实测记录（2026-12-01，本机 12 核/15 GiB，Docker 29.10）

- 环境：`deploy/docker-compose.yml`，`PUBLIC_DOMAIN=localhost`（Caddy 内部 CA），10 队 × 2 靶机（busybox httpd，`/flag` 由平台写入），回合 120s。
- 偏差：`docker compose build` 在本机因镜像内 pnpm 拉取停滞，改用宿主机构建前端与 `platform` 二进制后打包为同名镜像，再 `up -d --no-build` 启动；平台与检查器行为不受影响。建赛与导入通过管理 API 完成（与 UI 同后端），未逐页操作浏览器。
- 计时：预先构建镜像，从 platform 容器创建到「开始比赛」25s。

## 记录表

| 项 | 结果 | 备注 |
|---|---|---|
| 验收 1：开赛耗时 | 25s（预构建；10 队/2 靶机/3 回合，120s/回合） | 建赛→导入→预检→待开赛→开始，API 驱动 |
| 验收 2：分数核对 | 3 回合 × 10 队一致；每队每回合攻击 50、防守 60，累计 330 | 每回合 psql 核对 `score_snapshots`；第 3 回合 Team01 防守 30（web 靶机 down） |
| 验收 3：kill 后防守分/恢复 | kill 后 Docker `Exited (137)`，下回合 web 防守 0（该队防守 30）；未自动复活；重置后 running，`port_changed=false`，端口 20000 | 运维台重置 |
| 验收 4：重启后一致性 | 第 3 回合中 restart platform，1.4s 恢复；rounds=3、settled=3、每回合 10 条快照、累计=各回合之和；20/20 容器 running 与 DB 一致 | 重启前后对照 rounds/gameboxes |

## 失败处理

- 分数不一致：先看 `score_snapshots` 与审计 `round.settled`/`round.recomputed`，再按 `docs/audit-replay.md` 复盘。
- 容器不恢复：运维台「对账」→「重置」；仍失败按 `docs/deploy.md` 检查 Docker 与端口池。
- 数据恢复：见 `docs/backup-restore.md`，演练前先做一次备份。
