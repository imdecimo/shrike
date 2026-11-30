-- name: InsertAntiCheatAlert :execrows
INSERT INTO anti_cheat_alerts (event_id, rule, severity, subject, detail)
VALUES ($1,$2,$3,$4,$5)
ON CONFLICT (event_id, rule, subject) DO NOTHING;

-- name: ListAntiCheatAlerts :many
SELECT * FROM anti_cheat_alerts
WHERE event_id=$1
ORDER BY created_at DESC, id DESC
LIMIT $2;

-- name: CountDistinctSubmittersForGameboxSince :one
SELECT count(DISTINCT submitter_team_id)::int
FROM flag_submissions
WHERE event_id=$1 AND round_id=$2 AND victim_gamebox_id=$3 AND is_valid AND created_at >= $4;

-- name: CountDistinctTeamsByIPSince :one
SELECT count(DISTINCT submitter_team_id)::int
FROM flag_submissions
WHERE event_id=$1 AND ip=$2 AND is_valid AND created_at >= $3;

-- name: ListTeamSubmissionCountsForRound :many
SELECT submitter_team_id, count(*)::int AS submissions
FROM flag_submissions
WHERE round_id=$1 AND is_valid
GROUP BY submitter_team_id;
