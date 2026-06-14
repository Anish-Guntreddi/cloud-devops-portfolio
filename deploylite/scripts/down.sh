#!/usr/bin/env bash
# down.sh — tear DeployLite down cleanly.
#
#   1. stop the orchestrator (by pid)
#   2. remove any leftover deploy containers (label deploylite.app)
#   3. docker compose down -v (drops Postgres + its volume)
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
OUT_DIR="$ROOT/.verify-out"

echo "==> [1/3] stopping orchestrator"
if [ -f "$OUT_DIR/server.pid" ]; then
  PID="$(cat "$OUT_DIR/server.pid" 2>/dev/null || true)"
  if [ -n "${PID:-}" ] && kill -0 "$PID" 2>/dev/null; then
    kill "$PID" 2>/dev/null || true
    for _ in $(seq 1 10); do
      kill -0 "$PID" 2>/dev/null || break
      sleep 0.5
    done
    kill -9 "$PID" 2>/dev/null || true
    echo "    stopped pid $PID"
  else
    echo "    no running orchestrator for pid ${PID:-<none>}"
  fi
  rm -f "$OUT_DIR/server.pid"
else
  echo "    no server.pid found"
fi
# Belt and suspenders: kill any stray binary instance.
pkill -f "$ROOT/bin/deploylite" 2>/dev/null || true

echo "==> [2/3] removing leftover deploy containers (label deploylite.app)"
LEFTOVERS="$(docker ps -aq --filter 'label=deploylite.app' 2>/dev/null || true)"
if [ -n "${LEFTOVERS:-}" ]; then
  # shellcheck disable=SC2086
  docker rm -f $LEFTOVERS >/dev/null 2>&1 || true
  echo "    removed: $(echo "$LEFTOVERS" | tr '\n' ' ')"
else
  echo "    none"
fi

echo "==> [3/3] docker compose down -v"
docker compose down -v || true

echo "==> DeployLite is down."
