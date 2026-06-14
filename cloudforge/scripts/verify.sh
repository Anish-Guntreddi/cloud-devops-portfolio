#!/usr/bin/env bash
# verify.sh — the CloudForge / LinkForge gate.
#
# Asserts, from a freshly-deployed cluster:
#   (a) every Deployment Available, the postgres StatefulSet rolled out, all pods Ready
#   (b) Ingress smoke: /healthz 200, create a link, list shows it, /r/{code} -> 302
#   (c) Monitoring: a LinkForge Prometheus target reports up == 1
#
# Prints a PASS/FAIL checklist and exits non-zero on any failed gate.
set -euo pipefail

NAMESPACE="linkforge"
RELEASE="linkforge"
HOST="linkforge.local"
PROM_SVC="${RELEASE}-prometheus"
PROM_PORT=9090

PASS=0
FAIL=0
declare -a RESULTS

pass() { RESULTS+=("PASS  $1"); PASS=$((PASS + 1)); }
fail() { RESULTS+=("FAIL  $1"); FAIL=$((FAIL + 1)); }
log()  { printf '\n\033[1;34m==>\033[0m %s\n' "$*"; }

# Cleanup any background port-forward on exit.
PF_PID=""
cleanup() {
  if [[ -n "${PF_PID}" ]] && kill -0 "${PF_PID}" 2>/dev/null; then
    kill "${PF_PID}" 2>/dev/null || true
    wait "${PF_PID}" 2>/dev/null || true
  fi
}
trap cleanup EXIT

# --- (a) rollout / readiness -------------------------------------------------
log "Gate (a): workloads Available and pods Ready"

if kubectl -n "${NAMESPACE}" wait --for=condition=Available deployment --all --timeout=180s; then
  pass "all Deployments report Available"
else
  fail "one or more Deployments not Available"
fi

if kubectl -n "${NAMESPACE}" rollout status statefulset/${RELEASE}-postgres --timeout=180s; then
  pass "postgres StatefulSet rolled out"
else
  fail "postgres StatefulSet did not roll out"
fi

# Every pod Ready (no pod with a non-ready container).
NOT_READY="$(kubectl -n "${NAMESPACE}" get pods \
  -o 'jsonpath={range .items[*]}{.metadata.name}{"\t"}{range .status.conditions[?(@.type=="Ready")]}{.status}{end}{"\n"}{end}' \
  | awk -F'\t' '$2!="True"{print $1}')"
if [[ -z "${NOT_READY}" ]]; then
  pass "every pod is Ready"
else
  fail "pods not Ready: ${NOT_READY//$'\n'/, }"
fi

# --- (b) ingress smoke -------------------------------------------------------
log "Gate (b): ingress smoke (health, create, list, redirect)"

CURL=(curl -sS --max-time 15 --resolve "${HOST}:80:127.0.0.1")

# /healthz returns 200
HEALTH_CODE="$("${CURL[@]}" -o /dev/null -w '%{http_code}' "http://${HOST}/healthz" || echo 000)"
if [[ "${HEALTH_CODE}" == "200" ]]; then
  pass "GET /healthz via ingress -> 200"
else
  fail "GET /healthz via ingress -> ${HEALTH_CODE} (expected 200)"
fi

# POST a link through the ingress.
TARGET_URL="https://example.com/cloudforge/$(date +%s)"
CREATE_JSON="$("${CURL[@]}" -X POST \
  -H 'Content-Type: application/json' \
  -d "{\"url\":\"${TARGET_URL}\"}" \
  "http://${HOST}/api/links" || echo '{}')"

CODE="$(printf '%s' "${CREATE_JSON}" | jq -r '.code // empty')"
if [[ -n "${CODE}" ]]; then
  pass "POST /api/links created code '${CODE}'"
else
  fail "POST /api/links did not return a code (body: ${CREATE_JSON})"
fi

# GET /api/links shows the new code.
if [[ -n "${CODE}" ]]; then
  LIST_JSON="$("${CURL[@]}" "http://${HOST}/api/links" || echo '{}')"
  if printf '%s' "${LIST_JSON}" | jq -e --arg c "${CODE}" '.links[]? | select(.code == $c)' >/dev/null; then
    pass "GET /api/links lists code '${CODE}'"
  else
    fail "GET /api/links did not include code '${CODE}'"
  fi
else
  fail "GET /api/links skipped (no code from create step)"
fi

# /r/{code} returns a 302 redirect to the target.
if [[ -n "${CODE}" ]]; then
  REDIR_HEADERS="$("${CURL[@]}" -I "http://${HOST}/r/${CODE}" || true)"
  REDIR_CODE="$(printf '%s' "${REDIR_HEADERS}" | awk 'NR==1{print $2}')"
  REDIR_LOC="$(printf '%s' "${REDIR_HEADERS}" | tr -d '\r' | awk -F': ' 'tolower($1)=="location"{print $2}')"
  if [[ "${REDIR_CODE}" == "302" ]]; then
    pass "GET /r/${CODE} -> 302 (Location: ${REDIR_LOC:-<none>})"
  else
    fail "GET /r/${CODE} -> ${REDIR_CODE:-000} (expected 302)"
  fi
else
  fail "GET /r/{code} skipped (no code from create step)"
fi

# --- (c) monitoring ----------------------------------------------------------
log "Gate (c): Prometheus has a LinkForge target with up == 1"

# Port-forward the Prometheus service in the background.
kubectl -n "${NAMESPACE}" port-forward "svc/${PROM_SVC}" "${PROM_PORT}:${PROM_PORT}" >/dev/null 2>&1 &
PF_PID=$!

# Wait for the forward to come up.
PROM_READY=0
for _ in $(seq 1 30); do
  if curl -sS --max-time 2 "http://localhost:${PROM_PORT}/-/ready" >/dev/null 2>&1; then
    PROM_READY=1
    break
  fi
  sleep 1
done

if [[ "${PROM_READY}" != "1" ]]; then
  fail "could not reach Prometheus via port-forward"
else
  # Give scrapes a moment to populate.
  UP_HITS=0
  for _ in $(seq 1 20); do
    Q="$(curl -sS --max-time 5 "http://localhost:${PROM_PORT}/api/v1/query?query=up" || echo '{}')"
    UP_HITS="$(printf '%s' "${Q}" | jq -r '
      [.data.result[]?
        | select((.metric.job == "linkforge") or (.metric.component == "api") or (.metric.component == "worker"))
        | select(.value[1] == "1")] | length' 2>/dev/null || echo 0)"
    if [[ "${UP_HITS}" =~ ^[0-9]+$ ]] && [[ "${UP_HITS}" -ge 1 ]]; then
      break
    fi
    sleep 3
  done
  if [[ "${UP_HITS}" =~ ^[0-9]+$ ]] && [[ "${UP_HITS}" -ge 1 ]]; then
    pass "Prometheus reports ${UP_HITS} LinkForge target(s) up == 1"
  else
    fail "no LinkForge target with up == 1 in Prometheus"
  fi
fi

# --- checklist ---------------------------------------------------------------
echo ""
echo "=================== CloudForge / LinkForge gate ==================="
for line in "${RESULTS[@]}"; do
  if [[ "${line}" == PASS* ]]; then
    printf '\033[1;32m%s\033[0m\n' "${line}"
  else
    printf '\033[1;31m%s\033[0m\n' "${line}"
  fi
done
echo "------------------------------------------------------------------"
printf 'Total: %d passed, %d failed\n' "${PASS}" "${FAIL}"
echo "=================================================================="

if [[ "${FAIL}" -gt 0 ]]; then
  echo "GATE: FAILED"
  exit 1
fi
echo "GATE: PASSED"
