#!/usr/bin/env bash
# 备份 Shrike 的 PostgreSQL 与上传目录。
# 用法：deploy/backup.sh [--dry-run]
#   COMPOSE_FILE     compose 文件路径（默认 deploy/docker-compose.yml）
#   BACKUP_DIR       备份目录（默认 ./backups）
#   RETENTION_DAYS   保留天数（默认 14）
set -euo pipefail

COMPOSE_FILE=${COMPOSE_FILE:-deploy/docker-compose.yml}
BACKUP_DIR=${BACKUP_DIR:-./backups}
RETENTION_DAYS=${RETENTION_DAYS:-14}
DRY_RUN=0
if [ "${1:-}" = "--dry-run" ]; then
  DRY_RUN=1
fi

ts=$(date +%Y%m%d-%H%M%S)
db_file="$BACKUP_DIR/db-$ts.sql.gz"
uploads_file="$BACKUP_DIR/uploads-$ts.tar.gz"
manifest="$BACKUP_DIR/manifest-$ts.sha256"

db_cmd=(docker compose -f "$COMPOSE_FILE" exec -T postgres pg_dump -U shrike --no-owner --no-privileges shrike)
uploads_cmd=(docker compose -f "$COMPOSE_FILE" exec -T platform tar -C /data -czf - uploads)

if [ "$DRY_RUN" = 1 ]; then
  echo "DRY-RUN: mkdir -p $BACKUP_DIR"
  printf 'DRY-RUN: %q ' "${db_cmd[@]}"
  echo "| gzip > $db_file"
  printf 'DRY-RUN: %q ' "${uploads_cmd[@]}"
  echo "> $uploads_file"
  echo "DRY-RUN: (cd $BACKUP_DIR && sha256sum $(basename "$db_file") $(basename "$uploads_file") > $(basename "$manifest"))"
  echo "DRY-RUN: find $BACKUP_DIR -type f -mtime +$RETENTION_DAYS -delete"
  exit 0
fi

mkdir -p "$BACKUP_DIR"

# 先写临时文件再改名，失败时不留下半个备份。
"${db_cmd[@]}" | gzip > "$db_file.tmp"
gzip -t "$db_file.tmp"
mv "$db_file.tmp" "$db_file"

"${uploads_cmd[@]}" > "$uploads_file.tmp"
mv "$uploads_file.tmp" "$uploads_file"

(
  cd "$BACKUP_DIR"
  sha256sum "$(basename "$db_file")" "$(basename "$uploads_file")" > "$(basename "$manifest")"
)

find "$BACKUP_DIR" -type f -mtime +"$RETENTION_DAYS" -delete
echo "backup complete: $db_file $uploads_file"
