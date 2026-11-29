-- name: InsertScoreSnapshot :exec
INSERT INTO score_snapshots
  (round_id, team_id, attack_points, defense_points, adjustment_points,
   round_total, cumulative_total, rank, last_score_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9);

-- name: DeleteScoreSnapshotsForRound :exec
DELETE FROM score_snapshots WHERE round_id=$1;

-- name: ListSnapshotsByRound :many
SELECT s.*, t.name AS team_name
FROM score_snapshots s JOIN teams t ON t.id=s.team_id
WHERE s.round_id=$1 ORDER BY s.rank, s.team_id;

-- name: ListLatestSnapshots :many
SELECT DISTINCT ON (s.team_id) s.*, t.name AS team_name
FROM score_snapshots s
JOIN rounds r ON r.id=s.round_id
JOIN teams t ON t.id=s.team_id
WHERE r.event_id=$1
ORDER BY s.team_id, r.seq DESC;

-- name: ListSnapshotsByEvent :many
SELECT s.*, r.seq AS round_seq, t.name AS team_name
FROM score_snapshots s
JOIN rounds r ON r.id=s.round_id
JOIN teams t ON t.id=s.team_id
WHERE r.event_id=$1
ORDER BY r.seq, s.rank, s.team_id;

-- name: ListSnapshotsByEventSeq :many
SELECT s.* FROM score_snapshots s
JOIN rounds r ON r.id=s.round_id
WHERE r.event_id=$1 AND r.seq=$2;
