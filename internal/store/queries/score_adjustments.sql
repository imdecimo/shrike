-- name: CreateScoreAdjustment :one
INSERT INTO score_adjustments (event_id, team_id, round_id, points, reason, created_by)
VALUES ($1,$2,$3,$4,$5,$6)
RETURNING *;

-- name: ListAdjustmentsByRound :many
SELECT * FROM score_adjustments WHERE round_id=$1 ORDER BY created_at, id;

-- name: SumAdjustmentsByRound :many
SELECT team_id, sum(points)::int AS points
FROM score_adjustments WHERE round_id=$1
GROUP BY team_id;
