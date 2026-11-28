#!/usr/bin/env bash
set -euo pipefail

BASE="${BASE:-http://localhost:8080}"
TOKEN="${ADMIN_BOOTSTRAP_TOKEN:-smoke-token}"
USER="${SMOKE_USER:-admin}"
PASS="${SMOKE_PASS:-smoke-password-123}"
COOKIE_JAR="$(mktemp)"
trap 'rm -f "$COOKIE_JAR"' EXIT

echo "1. healthz"
curl -fsS "$BASE/healthz" | grep -q '"status":"ok"'

echo "2. setup status"
curl -fsS "$BASE/api/setup/status" | grep -q 'needs_setup'

echo "3. setup admin"
curl -fsS -X POST "$BASE/api/setup" \
  -H 'Content-Type: application/json' \
  -d "{\"token\":\"$TOKEN\",\"username\":\"$USER\",\"password\":\"$PASS\"}" \
  | grep -q "$USER"

echo "4. login"
curl -fsS -c "$COOKIE_JAR" -X POST "$BASE/api/auth/login" \
  -H 'Content-Type: application/json' \
  -d "{\"username\":\"$USER\",\"password\":\"$PASS\"}" \
  | grep -q '"csrf_token"'

echo "5. me"
curl -fsS -b "$COOKIE_JAR" "$BASE/api/auth/me" | grep -q "$USER"

echo "smoke ok"
