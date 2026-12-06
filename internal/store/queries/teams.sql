-- name: CreateTeam :one
INSERT INTO teams (event_id, name, affiliation, invite_code, status)
VALUES ($1,$2,$3,$4,$5) RETURNING *;

-- name: GetTeam :one
SELECT * FROM teams WHERE id=$1;

-- name: GetTeamByInviteCode :one
SELECT * FROM teams WHERE invite_code=$1;

-- name: GetTeamForUser :one
SELECT t.* FROM teams t JOIN team_members m ON m.team_id=t.id
WHERE t.event_id=$1 AND m.user_id=$2;

-- name: ListTeamsByEvent :many
SELECT t.*, (SELECT count(*) FROM team_members m WHERE m.team_id=t.id) AS member_count
FROM teams t WHERE t.event_id=$1 ORDER BY t.created_at;

-- name: UpdateTeam :exec
UPDATE teams SET name=$2, affiliation=$3, updated_at=now() WHERE id=$1;

-- name: UpdatePendingTeamStatus :execrows
UPDATE teams SET status=$2, updated_at=now() WHERE id=$1 AND status='pending';

-- name: DeleteTeam :exec
DELETE FROM teams WHERE id=$1;

-- name: AddTeamMember :exec
INSERT INTO team_members (team_id,user_id,event_id,role) VALUES ($1,$2,$3,$4);

-- name: GetTeamMember :one
SELECT * FROM team_members WHERE team_id=$1 AND user_id=$2;

-- name: ListTeamMembers :many
SELECT m.team_id, m.user_id, u.username, u.avatar_path, m.role, m.created_at
FROM team_members m JOIN users u ON u.id=m.user_id
WHERE m.team_id=$1 ORDER BY m.role, u.username;

-- name: CountTeamMembers :one
SELECT count(*) FROM team_members WHERE team_id=$1;

-- name: DeleteTeamMember :exec
DELETE FROM team_members WHERE team_id=$1 AND user_id=$2;

-- name: GetTeamByEventAndName :one
SELECT * FROM teams WHERE event_id=$1 AND name=$2;

-- name: ListApprovedTeamsByEvent :many
SELECT * FROM teams WHERE event_id=$1 AND status='approved' ORDER BY name;
