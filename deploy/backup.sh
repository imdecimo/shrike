#!/usr/bin/env bash
# 备份 Shrike 的 PostgreSQL 与上传目录。
# 用法：deploy/backup.sh [--dry-run]
#   COMPOSE_FILE     compose 文件路径（默认 deploy/docker-compose.yml）
#   BACKUP_DIR       备份目录（默认 ./backups）
#   RETENTION_DAYS   保留天数（默认 14）
set -euo pipefail
umask 077

COMPOSE_FILE=${COMPOSE_FILE:-deploy/docker-compose.yml}
BACKUP_DIR=${BACKUP_DIR:-./backups}
RETENTION_DAYS=${RETENTION_DAYS:-14}
DRY_RUN=0

usage() {
  cat <<'EOF'
用法：deploy/backup.sh [--dry-run]

  --dry-run   只打印将要执行的命令，不创建目录、不加锁、不写文件
  --help      显示本帮助

环境变量：
  COMPOSE_FILE      compose 文件路径（默认 deploy/docker-compose.yml）
  BACKUP_DIR        备份目录（默认 ./backups）
  RETENTION_DAYS    保留天数（默认 14）
EOF
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --dry-run) DRY_RUN=1 ;;
    --help|-h) usage; exit 0 ;;
    *)
      echo "error: unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
  shift
done

if ! [[ $RETENTION_DAYS =~ ^[0-9]+$ ]]; then
  echo "error: RETENTION_DAYS must be a non-negative integer (got: $RETENTION_DAYS)" >&2
  exit 2
fi

ts=$(date +%Y%m%d-%H%M%S)
db_file="$BACKUP_DIR/db-$ts.sql.gz"
uploads_file="$BACKUP_DIR/uploads-$ts.tar.gz"
manifest="$BACKUP_DIR/manifest-$ts.sha256"

db_cmd=(docker compose -f "$COMPOSE_FILE" exec -T postgres pg_dump -U shrike --no-owner --no-privileges shrike)
# 用 run --rm --no-deps 而不是 exec：平台容器可能在恢复/维护时处于停止状态。
# 镜像 ENTRYPOINT 是 /platform，必须显式 --entrypoint tar，否则会跑成平台进程。
uploads_cmd=(docker compose -f "$COMPOSE_FILE" run --rm --no-deps -T --entrypoint tar platform -C /data -czf - uploads)

if [ "$DRY_RUN" = 1 ]; then
  printf 'DRY-RUN: mkdir -p %q\n' "$BACKUP_DIR"
  printf 'DRY-RUN: '
  printf '%q ' "${db_cmd[@]}"
  printf '| gzip > %q\n' "$db_file.tmp"
  printf 'DRY-RUN: gzip -t %q\n' "$db_file.tmp"
  printf 'DRY-RUN: mv %q %q\n' "$db_file.tmp" "$db_file"
  printf 'DRY-RUN: '
  printf '%q ' "${uploads_cmd[@]}"
  printf '> %q\n' "$uploads_file.tmp"
  printf 'DRY-RUN: tar -tzf %q\n' "$uploads_file.tmp"
  printf 'DRY-RUN: mv %q %q\n' "$uploads_file.tmp" "$uploads_file"
  printf 'DRY-RUN: (cd %q && sha256sum %q %q > %q)\n' \
    "$BACKUP_DIR" "$(basename "$db_file")" "$(basename "$uploads_file")" "$(basename "$manifest").tmp"
  printf 'DRY-RUN: mv %q %q\n' "$manifest.tmp" "$manifest"
  printf 'DRY-RUN: find %q -type f -mtime +%q \\( -name %q -o -name %q -o -name %q -o -name %q \\) -delete\n' \
    "$BACKUP_DIR" "$RETENTION_DAYS" 'db-*' 'uploads-*' 'manifest-*' '*.tmp'
  printf 'DRY-RUN: echo "backup complete: %s %s"\n' "$db_file" "$uploads_file"
  exit 0
fi

mkdir -p "$BACKUP_DIR"

# 三个产物是一个整体：只有 manifest 改名成功才算提交，否则退出码清理掉
# 本进程已经改名完成的 db/uploads，避免留下“有 dump 没 manifest”的半套备份。
# db_done/uploads_done 只在本进程 mv 成功后置 1；拿不到锁或更早失败的后进
# 进程不会删掉持锁进程同秒时间戳的产物。
committed=0
db_done=0
uploads_done=0
cleanup() {
  rm -f "$db_file.tmp" "$uploads_file.tmp" "$manifest.tmp"
  if [ "$committed" -eq 0 ]; then
    if [ "$db_done" -eq 1 ]; then
      rm -f "$db_file"
    fi
    if [ "$uploads_done" -eq 1 ]; then
      rm -f "$uploads_file"
    fi
  fi
}
trap cleanup EXIT

# 同一时间只允许一个备份进程；cron 重叠时后来的直接失败，不排队堆积。
if command -v flock >/dev/null 2>&1; then
  exec 9>"$BACKUP_DIR/.lock"
  if ! flock -n 9; then
    echo "error: 另一个备份正在运行（锁：$BACKUP_DIR/.lock）" >&2
    exit 1
  fi
else
  echo "警告：未安装 flock，跳过并发锁" >&2
fi

# 先写临时文件再改名，失败时不留下半个备份（EXIT trap 清理残留 .tmp）。
"${db_cmd[@]}" | gzip > "$db_file.tmp"
gzip -t "$db_file.tmp"
mv "$db_file.tmp" "$db_file"
db_done=1

"${uploads_cmd[@]}" > "$uploads_file.tmp"
tar -tzf "$uploads_file.tmp" >/dev/null
mv "$uploads_file.tmp" "$uploads_file"
uploads_done=1

(
  cd "$BACKUP_DIR"
  sha256sum "$(basename "$db_file")" "$(basename "$uploads_file")" > "$(basename "$manifest").tmp"
)
mv "$manifest.tmp" "$manifest"
committed=1

find "$BACKUP_DIR" -type f -mtime +"$RETENTION_DAYS" \
  \( -name 'db-*' -o -name 'uploads-*' -o -name 'manifest-*' -o -name '*.tmp' \) -delete
echo "backup complete: $db_file $uploads_file"
