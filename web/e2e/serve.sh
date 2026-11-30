#!/usr/bin/env bash
# 启动 E2E 服务：重建独立数据库、构建前端、以 fake 运行时启动平台。
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/../.." && pwd)
ADMIN_DSN=${E2E_ADMIN_DSN:-postgres://shrike:shrike@localhost:55432/postgres?sslmode=disable}
E2E_DSN=${E2E_DATABASE_URL:-postgres://shrike:shrike@localhost:55432/shrike_e2e?sslmode=disable}

# 重建库之前确认目标确实叫 shrike_e2e；忽略 ?sslmode 等查询串。
case "${E2E_DSN%%\?*}" in
  */shrike_e2e) ;;
  *)
    echo "E2E_DATABASE_URL must point at shrike_e2e" >&2
    exit 2
    ;;
esac

psql "$ADMIN_DSN" -X -q -v ON_ERROR_STOP=1 \
  -c 'DROP DATABASE IF EXISTS shrike_e2e' \
  -c 'CREATE DATABASE shrike_e2e'

cd "$ROOT"
pnpm -C web build

export APP_ENV=development
export HTTP_ADDR=127.0.0.1:18080
export DATABASE_URL="$E2E_DSN"
export SECRET_KEY=0123456789abcdef0123456789abcdef
export ADMIN_BOOTSTRAP_TOKEN=e2e-bootstrap-token
export GAMEBOX_RUNTIME=fake
export CHECKER_DIR="$ROOT/checkers"
UPLOAD_DIR=$(mktemp -d)  # exec 之后 trap 不会执行；该临时目录留给系统临时目录清理。
export UPLOAD_DIR
export PUBLIC_HOST=127.0.0.1
export PORT_RANGE_START=19000
export PORT_RANGE_END=19100
export TRUST_PROXY=${TRUST_PROXY:-false}
exec go run ./cmd/server
