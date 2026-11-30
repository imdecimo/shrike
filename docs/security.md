# 安全与反作弊

## 反作弊告警（只告警，不判罚）

| 规则 | 触发条件 | subject |
|---|---|---|
| `shared_flag` | 同一靶机 Flag 在 10 秒内被 ≥3 支队伍提交 | `flag:<round_seq>:<gamebox_id>` |
| `ip_cluster` | 同一 IP 在 30 分钟内被 ≥2 支队伍提交 | `ip:<ip>` |
| `volume_spike` | 单队回合提交量 > 均值 + 3σ（结算时评估） | `volume:<round_id>:<team_id>` |

- 告警写入 `anti_cheat_alerts`，按 `(event_id, rule, subject)` 去重；管理端运维台「反作弊告警」面板每 10 秒刷新。
- `detail` 只含队伍数、提交数、IP 等，不含 Flag 明文或哈希。
- 告警不改变提交结果，也不自动加减分。

## WebSocket

- 每“用户或大屏 token + 赛事”最多 5 条连接，超限返回 429 `too_many_connections`。
- Origin 校验：带 `Origin` 的请求，其 host 必须等于请求 Host（同源）或 `PUBLIC_BASE_URL` 的 host，否则返回 403 `bad_origin`；不带 `Origin` 的非浏览器客户端放行。
- 赛事无订阅者后内存状态回收；客户端重连按 `since` 增量回放，无法回放时返回快照。
- 快照失败只回 `snapshot_unavailable`，内部错误写服务日志。

## 已知边界

- 反作弊规则是启发式告警，误报由 Staff 人工判断；不做自动封禁。
- 共享 Flag 规则依赖“10 秒窗口内已写入的提交”，极端并发下可能迟到一次评估。
- `volume_spike` 需要至少 3 支有提交的队伍才会评估；告警按去重键冻结首次 `detail`，后续命中不会更新计数。
- 单实例内存 hub 与连接计数；多副本部署不在 v1 范围。
