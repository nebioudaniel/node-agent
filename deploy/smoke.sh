#!/bin/sh
# End-to-end smoke test for a running stack. Uses only curl.
#
# Usage:
#   TC_ADMIN_PASSWORD='...' ./deploy/smoke.sh [BASE_URL]
#   TC_ADMIN_PASSWORD='...' EXPECT_WORKER=1 ./deploy/smoke.sh https://server
#
# BASE_URL defaults to http://127.0.0.1:8080 (the compose Caddy port).
# Exit codes: 0 all checks passed, 1 a check failed, 2 bad usage.
set -eu

BASE=${1:-${TC_SMOKE_URL:-http://127.0.0.1:8080}}
BASE=${BASE%/}
ADMIN=${TC_ADMIN_PASSWORD:-}
EXPECT_WORKER=${EXPECT_WORKER:-0}

if [ -z "$ADMIN" ]; then
	echo "usage: TC_ADMIN_PASSWORD='...' $0 [BASE_URL]" >&2
	exit 2
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM
jar="$tmp/admin.jar"

fail() {
	echo "FAIL: $*" >&2
	exit 1
}
pass() {
	echo "PASS: $*"
}

# 1. Liveness through Caddy.
body=$(curl -fsS --max-time 10 "$BASE/api/healthz") || fail "GET /api/healthz"
[ "$body" = '{"status":"ok"}' ] || fail "health body was $body"
pass "healthz"

# 2. Admin endpoints must reject an unauthenticated caller.
code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 "$BASE/api/v1/workers")
[ "$code" = "401" ] || fail "unauthenticated /v1/workers returned $code, want 401"
pass "unauthenticated request is rejected"

# 3. Log in.
escaped=$(printf '%s' "$ADMIN" | sed 's/\\/\\\\/g; s/"/\\"/g')
curl -fsS --max-time 10 -c "$jar" -o /dev/null \
	-X POST "$BASE/api/v1/admin/login" \
	-H 'Content-Type: application/json' \
	-d "{\"password\":\"$escaped\"}" || fail "admin login"
pass "admin login"

# 4. Create a short-lived, single-use join token.
resp=$(curl -fsS --max-time 10 -b "$jar" \
	-X POST "$BASE/api/v1/join-tokens" \
	-H 'Content-Type: application/json' \
	-d '{"ttl_seconds":300,"max_uses":1}') || fail "create join token"
token=$(printf '%s' "$resp" | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')
[ -n "$token" ] || fail "join-token response had no token"
pass "create join token"

# 5. The worker list must be a JSON array (shape check without jq).
workers=$(curl -fsS --max-time 10 -b "$jar" "$BASE/api/v1/workers") || fail "list workers"
case "$workers" in
'['*']') ;;
*) fail "workers response is not a JSON array: $workers" ;;
esac
pass "list workers"

if [ "$EXPECT_WORKER" = "1" ]; then
	printf '%s' "$workers" | grep -q '"id":"wrk_' || fail "no online worker in the list"
	pass "at least one worker enrolled"
fi

echo "OK: smoke test passed against $BASE"
