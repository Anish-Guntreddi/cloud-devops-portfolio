#!/usr/bin/env bash
# Generate continuous mixed traffic so the Grafana dashboard visibly moves.
set -euo pipefail
SVC="${1:-http://localhost:28080}"
DURATION="${2:-120}"
echo "Generating mixed traffic against $SVC for ${DURATION}s (Ctrl-C to stop)..."
end="$(( $(date +%s) + DURATION ))"
while [ "$(date +%s)" -lt "$end" ]; do
  curl -fsS -o /dev/null "$SVC/api/work" || true
  curl -fsS -o /dev/null "$SVC/api/roll" || true
  [ "$(( RANDOM % 5 ))" -eq 0 ] && curl -fsS -o /dev/null "$SVC/api/slow?ms=900" || true
  [ "$(( RANDOM % 8 ))" -eq 0 ] && curl -s -o /dev/null "$SVC/api/error?rate=1" >/dev/null 2>&1 || true
done
echo "done."
