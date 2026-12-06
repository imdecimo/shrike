-- name: GetUserByUsername :one
SELECT * FROM users WHERE username = $1;

-- name: GetUserByID :one
SELECT * FROM users WHERE id = $1;

-- name: CreateUser :one
INSERT INTO users (username, password_hash, global_role)
VALUES ($1, $2, $3)
RETURNING *;

-- name: CountPlatformAdmins :one
SELECT count(*) FROM users WHERE global_role = 'platform_admin' AND disabled = false;

-- name: SetUserDisabled :exec
UPDATE users SET disabled = $2, updated_at = now() WHERE id = $1;

-- name: UpdatePassword :exec
UPDATE users SET password_hash = $2, updated_at = now() WHERE id = $1;

-- name: UpdateLoginSuccess :exec
UPDATE users
SET failed_login_count = 0, locked_until = NULL, last_login_at = now(), updated_at = now()
WHERE id = $1;

-- name: UpdateLoginFailure :one
UPDATE users
SET failed_login_count = failed_login_count + 1,
    locked_until = CASE
        WHEN failed_login_count + 1 >= 10 THEN now() + interval '15 minutes'
        ELSE locked_until
    END,
    updated_at = now()
WHERE id = $1
RETURNING failed_login_count, locked_until;

-- name: ListUsers :many
SELECT id, username, global_role, disabled, avatar_path, created_at FROM users ORDER BY id;

-- name: UpdateUserAvatar :exec
UPDATE users SET avatar_path = $2, updated_at = now() WHERE id = $1;
