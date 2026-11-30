-- name: InsertFlagSubmission :one
INSERT INTO flag_submissions
  (event_id, round_id, submitter_team_id, victim_gamebox_id, flag_hash, is_valid, reason, points, ip)
VALUES ($1,$2,$3,$4,$5,true,'',$6,$7)
RETURNING *;

-- name: GetGameboxByFlagHash :one
SELECT * FROM gameboxes
WHERE event_id=$1 AND current_flag_hash=$2 AND current_flag_round=$3
  AND status <> 'removed';

-- name: ListValidSubmissionsByRound :many
SELECT * FROM flag_submissions
WHERE round_id=$1 AND is_valid
ORDER BY created_at, id;

-- name: SetSubmissionPoints :exec
UPDATE flag_submissions SET points=$2 WHERE id=$1;

-- name: ListSubmissionsForTeam :many
SELECT s.id, s.round_id, r.seq AS round_seq, s.victim_gamebox_id,
       tg.name AS target_name, t.name AS victim_team_name,
       s.is_valid, s.reason, s.points, s.created_at
FROM flag_submissions s
JOIN rounds r ON r.id=s.round_id
JOIN gameboxes g ON g.id=s.victim_gamebox_id
JOIN targets tg ON tg.id=g.target_id
JOIN teams t ON t.id=g.team_id
WHERE s.event_id=$1 AND s.submitter_team_id=$2
ORDER BY s.created_at DESC;

-- name: ListValidSubmissionsWithTarget :many
SELECT s.*, g.target_id, tg.name AS target_name, tg.attack_points
FROM flag_submissions s
JOIN gameboxes g ON g.id=s.victim_gamebox_id
JOIN targets tg ON tg.id=g.target_id
WHERE s.round_id=$1 AND s.is_valid
ORDER BY s.created_at, s.id;

-- name: CountSubmissionsSince :one
SELECT count(*) FROM flag_submissions
WHERE event_id=$1 AND is_valid AND created_at >= $2;

-- name: ListRecentSubmissions :many
SELECT s.id, s.round_id, r.seq AS round_seq, s.submitter_team_id,
       t.name AS submitter_team_name, vt.name AS victim_team_name,
       g.target_id, tg.name AS target_name, s.points, s.created_at
FROM flag_submissions s
JOIN rounds r ON r.id=s.round_id
JOIN teams t ON t.id=s.submitter_team_id
JOIN gameboxes g ON g.id=s.victim_gamebox_id
JOIN teams vt ON vt.id=g.team_id
JOIN targets tg ON tg.id=g.target_id
WHERE s.event_id=$1 AND s.is_valid
ORDER BY s.created_at DESC
LIMIT 50;

-- name: GetSubmissionView :one
SELECT s.id, s.round_id, r.seq AS round_seq, s.submitter_team_id,
       t.name AS submitter_team_name, vt.name AS victim_team_name,
       g.target_id, tg.name AS target_name, s.points, s.created_at
FROM flag_submissions s
JOIN rounds r ON r.id=s.round_id
JOIN teams t ON t.id=s.submitter_team_id
JOIN gameboxes g ON g.id=s.victim_gamebox_id
JOIN teams vt ON vt.id=g.team_id
JOIN targets tg ON tg.id=g.target_id
WHERE s.id=$1;

-- name: ListSubmissionViewsByRound :many
SELECT s.id, s.round_id, r.seq AS round_seq, s.submitter_team_id,
       t.name AS submitter_team_name, vt.name AS victim_team_name,
       g.target_id, tg.name AS target_name, s.points, s.created_at
FROM flag_submissions s
JOIN rounds r ON r.id=s.round_id
JOIN teams t ON t.id=s.submitter_team_id
JOIN gameboxes g ON g.id=s.victim_gamebox_id
JOIN teams vt ON vt.id=g.team_id
JOIN targets tg ON tg.id=g.target_id
WHERE s.round_id=$1
ORDER BY s.created_at, s.id;

-- name: CountValidSubmissionsByEvent :one
SELECT count(*) FROM flag_submissions WHERE event_id=$1 AND is_valid;

-- name: ListSubmissionsForExport :many
SELECT s.id, r.seq AS round_seq, st.name AS submitter_team_name,
       vt.name AS victim_team_name, tg.name AS target_name,
       s.points, s.created_at, s.ip
FROM flag_submissions s
JOIN rounds r ON r.id = s.round_id
JOIN teams st ON st.id = s.submitter_team_id
JOIN gameboxes g ON g.id = s.victim_gamebox_id
JOIN teams vt ON vt.id = g.team_id
JOIN targets tg ON tg.id = g.target_id
WHERE s.event_id = $1 AND s.is_valid
ORDER BY s.created_at, s.id;
