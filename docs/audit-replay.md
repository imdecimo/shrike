# 审计复盘

目标：仅凭 `audit_logs` 还原一次“重置 + 加减分 + 重算”。

1. 打开赛事详情「审计」页签，或用 API：
   `GET /api/admin/audit?event_id=<id>&limit=200`
2. 依次找到（时间倒序）：
   - `gamebox.reset_requested`：`detail.gamebox_id`、`detail.self=false`、操作者；
   - `score.adjusted`：`detail.team_id`、`detail.round_id`、`detail.points`、`detail.reason`；
   - `round.recomputed`：`detail.from_seq`、`detail.rounds`。
3. 对照 `score_adjustments` 与 `score_snapshots` 复核结果；导出审计 CSV 作为附件。
4. 若顺序或操作者不符，按 `created_at`、`actor_user_id`、`ip` 追溯。
