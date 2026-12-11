-- name: AllocatePort :one
INSERT INTO port_allocations (port, event_id, gamebox_id, kind)
SELECT p, sqlc.arg(event_id), sqlc.arg(gamebox_id), sqlc.arg(kind)
FROM generate_series(sqlc.arg(start_port)::int, sqlc.arg(end_port)::int) AS p
WHERE NOT EXISTS (SELECT 1 FROM port_allocations pa WHERE pa.port = p)
ORDER BY p
LIMIT 1
ON CONFLICT (port) DO NOTHING
RETURNING port;

-- name: GetPortAllocationForGamebox :many
SELECT * FROM port_allocations WHERE gamebox_id = sqlc.arg(gamebox_id)::bigint;

-- name: DeletePortAllocationsForGamebox :exec
DELETE FROM port_allocations WHERE gamebox_id = sqlc.arg(gamebox_id)::bigint;

-- name: DeletePortAllocationsForGameboxKind :exec
DELETE FROM port_allocations
WHERE gamebox_id = sqlc.arg(gamebox_id)::bigint AND kind = sqlc.arg(kind);

-- name: CountPortAllocationsByEvent :one
SELECT count(*) FROM port_allocations WHERE event_id=$1;
