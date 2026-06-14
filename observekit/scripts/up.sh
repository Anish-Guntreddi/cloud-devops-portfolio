#!/usr/bin/env bash
# Bring the full ObserveKit stack up from a clean state and wait until every
# component answers its readiness endpoint.
set -euo pipefail
cd "$(dirname "$0")/.."

echo "▶ Building + starting the ObserveKit stack..."
docker compose up -d --build

wait_http() {
  local url="$1" name="$2" tries="${3:-90}"
  printf "  waiting for %-14s" "$name"
  for i in $(seq 1 "$tries"); do
    if curl -fsS -o /dev/null "$url" 2>/dev/null; then echo " ✓"; return 0; fi
    printf "."
    sleep 2
  done
  echo " ✗"
  echo "    $name never became ready at $url" >&2
  return 1
}

echo "▶ Waiting for components..."
wait_http http://localhost:28080/healthz   "demo-service"
wait_http http://localhost:29090/-/ready    "prometheus"
wait_http http://localhost:29093/-/ready    "alertmanager"
wait_http http://localhost:29094/healthz    "alert-sink"
wait_http http://localhost:23100/ready      "loki"
wait_http http://localhost:23200/ready      "tempo"
wait_http http://localhost:23000/api/health "grafana"

cat <<'EOF'

✅ ObserveKit is up.
   Grafana        http://localhost:23000  ("ObserveKit — Service Overview" dashboard)
   Prometheus     http://localhost:29090
   Alertmanager   http://localhost:29093
   Demo service   http://localhost:28080  (/api/work /api/slow /api/roll /api/error)

   Next:  make verify   # drive the gate (metrics + logs + traces + a live alert)
          make traffic  # generate continuous load to watch the dashboard move
EOF
