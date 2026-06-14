#!/usr/bin/env bash
# verify.sh — the DeployLite gate.
#
# Proves the full push-to-deploy lifecycle end to end:
#   1. orchestrator /healthz is up
#   2. good deploy v1 -> live, proxied /version == v1
#   3. bad deploy v2 (FAIL_HEALTH) -> failed, live STILL v1 (not promoted)
#   4. good deploy v3 -> live == v3
#   5. rollback -> live back to previous good (v1), proxied matches
#   6. SSE log stream for the v1 build returns at least one non-empty line
#
# Exits non-zero on any failed gate and prints a PASS/FAIL checklist.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PORT="${PORT:-9000}"
BASE="http://127.0.0.1:$PORT"
APP="sample"
POLL_TIMEOUT="${POLL_TIMEOUT:-120}"

PASS=0
FAIL=0
declare -a RESULTS

pass() { RESULTS+=("PASS  $1"); PASS=$((PASS + 1)); }
failed() { RESULTS+=("FAIL  $1"); FAIL=$((FAIL + 1)); }

require() { command -v "$1" >/dev/null 2>&1 || { echo "ERROR: '$1' is required" >&2; exit 2; }; }
require curl
require jq

print_checklist() {
  echo ""
  echo "================ DeployLite verify checklist ================"
  for r in "${RESULTS[@]}"; do echo "  $r"; done
  echo "------------------------------------------------------------"
  echo "  PASS: $PASS    FAIL: $FAIL"
  echo "============================================================"
}
trap print_checklist EXIT

# get JSON; prints body to stdout
get() { curl -fsS "$BASE$1"; }

# trigger a deploy; echoes the build_id
trigger_deploy() {
  local commit="$1" env_json="${2:-}"
  local body
  if [ -n "$env_json" ]; then
    body=$(jq -nc --arg c "$commit" --argjson e "$env_json" '{commit:$c, env:$e}')
  else
    body=$(jq -nc --arg c "$commit" '{commit:$c}')
  fi
  curl -fsS -X POST "$BASE/api/apps/$APP/deploy" \
    -H 'Content-Type: application/json' -d "$body"
}

# poll until the deploy with given id reaches a terminal status; echoes status
wait_deploy_status() {
  local deploy_id="$1" want="$2"
  local deadline=$(( $(date +%s) + POLL_TIMEOUT ))
  while [ "$(date +%s)" -lt "$deadline" ]; do
    local st
    st=$(get "/api/apps/$APP/deploys" | jq -r --argjson id "$deploy_id" '.[] | select(.id==$id) | .status' || true)
    if [ "$st" = "$want" ]; then echo "$st"; return 0; fi
    if [ "$st" = "failed" ] && [ "$want" != "failed" ]; then echo "$st"; return 1; fi
    sleep 2
  done
  echo "timeout"
  return 1
}

# poll until live version equals want
wait_live_version() {
  local want="$1"
  local deadline=$(( $(date +%s) + POLL_TIMEOUT ))
  while [ "$(date +%s)" -lt "$deadline" ]; do
    local v
    v=$(get "/api/apps/$APP/live" 2>/dev/null | jq -r '.version // empty' || true)
    if [ "$v" = "$want" ]; then return 0; fi
    sleep 2
  done
  return 1
}

live_version() { get "/api/apps/$APP/live" 2>/dev/null | jq -r '.version // empty'; }
proxied_version() { curl -fsS "$BASE/proxy/$APP/version" 2>/dev/null | jq -r '.version // empty'; }

############################################
# 1. orchestrator healthz
############################################
echo "==> [1] orchestrator /healthz"
if curl -fsS "$BASE/healthz" | jq -e '.status=="ok"' >/dev/null 2>&1; then
  pass "1. orchestrator /healthz returns 200 ok"
else
  failed "1. orchestrator /healthz"
  exit 1
fi

############################################
# 2. good deploy v1
############################################
echo "==> [2] deploy good v1"
RESP_V1=$(trigger_deploy "v1")
BUILD_V1=$(echo "$RESP_V1" | jq -r '.build_id')
DEPLOY_V1=$(echo "$RESP_V1" | jq -r '.deploy_id')
echo "    v1 build=$BUILD_V1 deploy=$DEPLOY_V1"

if wait_deploy_status "$DEPLOY_V1" "live" >/dev/null; then
  if [ "$(get "/api/apps/$APP/builds" | jq -r --argjson id "$BUILD_V1" '.[]|select(.id==$id)|.status')" = "success" ] \
     && wait_live_version "v1" \
     && [ "$(live_version)" = "v1" ] \
     && [ "$(proxied_version)" = "v1" ]; then
    pass "2. v1 built, deployed live, /live and /proxy report v1"
  else
    failed "2. v1 deploy verification (live=$(live_version) proxied=$(proxied_version))"
  fi
else
  failed "2. v1 deploy did not reach live"
fi

############################################
# 3. bad deploy v2 (must NOT be promoted)
############################################
echo "==> [3] deploy bad v2 (FAIL_HEALTH=true)"
RESP_V2=$(trigger_deploy "v2" '{"FAIL_HEALTH":"true"}')
DEPLOY_V2=$(echo "$RESP_V2" | jq -r '.deploy_id')
echo "    v2 deploy=$DEPLOY_V2"

if wait_deploy_status "$DEPLOY_V2" "failed" >/dev/null; then
  # Give the system a beat; live must remain v1.
  sleep 1
  if [ "$(live_version)" = "v1" ] && [ "$(proxied_version)" = "v1" ]; then
    pass "3. bad v2 failed; live STILL v1 (not promoted); /proxy still v1"
  else
    failed "3. bad v2 wrongly affected live (live=$(live_version) proxied=$(proxied_version))"
  fi
else
  failed "3. bad v2 did not reach failed status"
fi

############################################
# 4. good deploy v3
############################################
echo "==> [4] deploy good v3"
RESP_V3=$(trigger_deploy "v3")
DEPLOY_V3=$(echo "$RESP_V3" | jq -r '.deploy_id')
echo "    v3 deploy=$DEPLOY_V3"

if wait_deploy_status "$DEPLOY_V3" "live" >/dev/null && wait_live_version "v3"; then
  if [ "$(live_version)" = "v3" ] && [ "$(proxied_version)" = "v3" ]; then
    pass "4. v3 deployed live; /live and /proxy report v3"
  else
    failed "4. v3 deploy verification (live=$(live_version) proxied=$(proxied_version))"
  fi
else
  failed "4. v3 deploy did not reach live"
fi

############################################
# 5. rollback (should go back to previous good = v1)
############################################
echo "==> [5] rollback"
RESP_RB=$(curl -fsS -X POST "$BASE/api/apps/$APP/rollback")
RB_TARGET=$(echo "$RESP_RB" | jq -r '.rollback_to')
RB_DEPLOY=$(echo "$RESP_RB" | jq -r '.deploy_id')
echo "    rollback target=$RB_TARGET deploy=$RB_DEPLOY"

if [ "$RB_TARGET" = "v1" ] && wait_deploy_status "$RB_DEPLOY" "live" >/dev/null && wait_live_version "v1"; then
  if [ "$(live_version)" = "v1" ] && [ "$(proxied_version)" = "v1" ]; then
    pass "5. rollback restored previous good version v1; /proxy matches"
  else
    failed "5. rollback verification (live=$(live_version) proxied=$(proxied_version))"
  fi
else
  failed "5. rollback did not restore v1 (target=$RB_TARGET)"
fi

############################################
# 6. SSE log stream for v1 build
############################################
echo "==> [6] SSE log stream for v1 build ($BUILD_V1)"
SSE_OUT=$(curl -fsS --max-time 6 "$BASE/api/builds/$BUILD_V1/logs/stream" 2>/dev/null | sed -n 's/^data: //p' | grep -v '^$' || true)
if [ -n "$SSE_OUT" ]; then
  LINE_COUNT=$(printf '%s\n' "$SSE_OUT" | wc -l | tr -d ' ')
  pass "6. SSE stream returned $LINE_COUNT non-empty log line(s)"
else
  failed "6. SSE stream returned no non-empty log lines"
fi

############################################
# result
############################################
if [ "$FAIL" -gt 0 ]; then
  echo ""
  echo "VERIFY FAILED: $FAIL gate(s) failed" >&2
  exit 1
fi
echo ""
echo "VERIFY PASSED: all $PASS gates green"
exit 0
