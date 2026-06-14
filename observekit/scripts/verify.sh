#!/usr/bin/env bash
# ObserveKit verification gate.
# Proves the three pillars are live AND that a forced error spike fires the
# configured alert end-to-end (Prometheus rule -> Alertmanager). Exits non-zero
# on any failed gate.
set -euo pipefail
cd "$(dirname "$0")/.."

PROM=http://localhost:29090
LOKI=http://localhost:23100
TEMPO=http://localhost:23200
AM=http://localhost:29093
SINK=http://localhost:29094
SVC=http://localhost:28080

fail() { echo "❌ FAIL: $1"; exit 1; }
ok()   { echo "   ✅ $1"; }

prom_count() { # $1 = promql -> number of result series
  curl -fsS -G --data-urlencode "query=$1" "$PROM/api/v1/query" | jq '.data.result | length'
}
prom_value() { # $1 = promql -> scalar value of first series (or "none")
  curl -fsS -G --data-urlencode "query=$1" "$PROM/api/v1/query" | jq -r '.data.result[0].value[1] // "none"'
}

echo "▶ Preflight: stack reachable?"
curl -fsS -o /dev/null "$SVC/healthz"  || fail "demo service unreachable — run 'make up' first"
curl -fsS -o /dev/null "$PROM/-/ready" || fail "prometheus not ready — run 'make up' first"
ok "stack reachable"

echo "▶ [1/7] Generating normal traffic..."
for _ in $(seq 1 60); do
  curl -fsS -o /dev/null "$SVC/api/work" || true
  curl -fsS -o /dev/null "$SVC/api/roll" || true
done
curl -fsS -o /dev/null "$SVC/api/slow?ms=1200" || true
ok "traffic generated"

echo "▶ [2/7] Application metrics present in Prometheus..."
for i in $(seq 1 30); do
  [ "$(prom_count 'app_http_requests_total')" -gt 0 ] && { ok "app_http_requests_total scraped"; break; }
  [ "$i" = 30 ] && fail "app metrics never appeared in Prometheus"
  sleep 2
done

echo "▶ [3/7] Latency histogram populated..."
for i in $(seq 1 20); do
  [ "$(prom_count 'app_http_server_duration_seconds_bucket')" -gt 0 ] && { ok "latency histogram present"; break; }
  [ "$i" = 20 ] && fail "latency histogram never appeared"
  sleep 2
done

echo "▶ [4/7] Logs flowing into Loki..."
START="$(( $(date +%s) - 900 ))000000000"
END="$(( $(date +%s) + 60 ))000000000"
for i in $(seq 1 30); do
  n="$(curl -fsS -G "$LOKI/loki/api/v1/query_range" \
        --data-urlencode 'query={service_name="observekit-demo"}' \
        --data-urlencode "start=$START" --data-urlencode "end=$END" \
        --data-urlencode 'limit=10' | jq '[.data.result[].values[]] | length')"
  if [ "${n:-0}" -gt 0 ]; then ok "found $n log lines in Loki"; break; fi
  [ "$i" = 30 ] && fail "no logs found in Loki"
  sleep 2
done

echo "▶ [5/7] Traces queryable in Tempo..."
for i in $(seq 1 30); do
  n="$(curl -fsS -G "$TEMPO/api/search" \
        --data-urlencode 'q={ resource.service.name = "observekit-demo" }' \
        --data-urlencode 'limit=5' | jq '.traces | length' 2>/dev/null || echo 0)"
  if [ "${n:-0}" -gt 0 ]; then ok "found $n traces in Tempo"; break; fi
  [ "$i" = 30 ] && fail "no traces found in Tempo"
  sleep 2
done

echo "▶ [6/7] Uptime probe green..."
for i in $(seq 1 20); do
  v="$(prom_value 'probe_success')"
  if [ "$v" = "1" ]; then ok "blackbox probe_success == 1"; break; fi
  [ "$i" = 20 ] && fail "uptime probe never green (last value: $v)"
  sleep 2
done

echo "▶ [7/7] Forcing an error spike -> HighErrorRate must FIRE..."
# The 500s here are intentional, so use plain curl (no -f/-S) and swallow output.
( for _ in $(seq 1 240); do curl -s -o /dev/null "$SVC/api/error?rate=1" >/dev/null 2>&1 || true; sleep 0.25; done ) &
GEN=$!
trap 'kill "$GEN" 2>/dev/null || true' EXIT
FIRED=""
for _ in $(seq 1 80); do
  firing="$(curl -fsS -G --data-urlencode 'query=ALERTS{alertname="HighErrorRate"}' "$PROM/api/v1/query" \
            | jq -r '[.data.result[] | select(.metric.alertstate=="firing")] | length')"
  if [ "${firing:-0}" -gt 0 ]; then FIRED=1; break; fi
  sleep 2
done
kill "$GEN" 2>/dev/null || true
trap - EXIT
[ -n "$FIRED" ] || fail "HighErrorRate alert never reached the firing state"
ok "HighErrorRate is FIRING in Prometheus"

for i in $(seq 1 20); do
  n="$(curl -fsS "$AM/api/v2/alerts" | jq '[.[] | select(.labels.alertname=="HighErrorRate")] | length')"
  if [ "${n:-0}" -gt 0 ]; then ok "Alertmanager shows HighErrorRate active"; break; fi
  [ "$i" = 20 ] && fail "Alertmanager never received the alert"
  sleep 2
done
# Alertmanager batches webhook delivery (group_wait), so give it a moment.
for i in $(seq 1 20); do
  sink_n="$(curl -fsS "$SINK/alerts" | jq '.count' 2>/dev/null || echo 0)"
  if [ "${sink_n:-0}" -gt 0 ]; then ok "alert-sink received $sink_n webhook notification(s)"; break; fi
  [ "$i" = 20 ] && echo "   ⚠️  alert-sink delivery not yet observed (non-gating)"
  sleep 2
done

cat <<'EOF'

🎉 ObserveKit verification PASSED
   metrics ✓   logs ✓   traces ✓   uptime ✓   live alert ✓
EOF
