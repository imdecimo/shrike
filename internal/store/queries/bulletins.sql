-- name: CreateBulletin :one
INSERT INTO bulletins (event_id,title,body,severity,published_at,created_by)
VALUES ($1,$2,$3,$4,$5,$6) RETURNING *;

-- name: GetBulletin :one
SELECT * FROM bulletins WHERE id=$1;

-- name: ListBulletinsByEvent :many
SELECT * FROM bulletins WHERE event_id=$1 ORDER BY created_at DESC;

-- name: ListPublishedBulletins :many
SELECT * FROM bulletins
WHERE event_id=$1 AND published_at IS NOT NULL AND published_at <= now()
ORDER BY published_at DESC
LIMIT 50;

-- name: UpdateBulletin :exec
UPDATE bulletins SET title=$2, body=$3, severity=$4, updated_at=now() WHERE id=$1;

-- name: PublishBulletin :execrows
UPDATE bulletins SET published_at=now(), updated_at=now()
WHERE id=$1 AND published_at IS NULL;

-- name: DeleteBulletin :exec
DELETE FROM bulletins WHERE id=$1;
