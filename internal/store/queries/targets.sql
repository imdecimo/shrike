-- name: CreateTarget :one
INSERT INTO targets (event_id,name,description,image,internal_port,env,flag_delivery,flag_file_path,
  checker_type,checker_path,checker_config,cpu_limit,memory_mb,pids_limit,attack_points,defense_points,enabled,order_index,
  ssh_enabled,ssh_port,ssh_user)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21) RETURNING *;

-- name: GetTarget :one
SELECT * FROM targets WHERE id=$1;

-- name: ListTargetsByEvent :many
SELECT * FROM targets WHERE event_id=$1 ORDER BY order_index, id;

-- name: UpdateTarget :exec
UPDATE targets
SET name=$2, description=$3, image=$4, internal_port=$5, env=$6, flag_delivery=$7,
    flag_file_path=$8, checker_type=$9, checker_path=$10, checker_config=$11,
    cpu_limit=$12, memory_mb=$13, pids_limit=$14, attack_points=$15, defense_points=$16,
    enabled=$17, order_index=$18, ssh_enabled=$19, ssh_port=$20, ssh_user=$21, updated_at=now()
WHERE id=$1;

-- name: DeleteTarget :exec
DELETE FROM targets WHERE id=$1;

-- name: ListEnabledTargetsByEvent :many
SELECT * FROM targets WHERE event_id=$1 AND enabled=true ORDER BY order_index, id;
