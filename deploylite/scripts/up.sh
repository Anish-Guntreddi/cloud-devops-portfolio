#!/usr/bin/env bash
# up.sh — bring up DeployLite from a clean state.
#
#  1. start Postgres (docker compose) and wait until healthy
#  2. build the orchestrator binary
#  3. start it in the background (nohup), pointed at the local db
#  4. wait for /healthz to return 200
#
# The orchestrator runs on the HOST so it can reach the Docker daemon to build
# and deploy the sample app. See RUNBOOK.md for the security model.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

OUT_DIR="$ROOT/.verify-out"
mkdir -p "$OUT_DIR" "$ROOT/bin"

PORT="${PORT:-9000}"
export PORT
export DATABASE_URL="${DATABASE_URL:-postgres://deploylite:deploylite@localhost:5433/deploylite?sslmode=disable}"
export WEBHOOK_SECRET="${WEBHOOK_SECRET:-deploylite-dev-secret}"

echo "==> [1/4] starting Postgres (docker compose up -d db)"
docker compose up -d db

echo "==> waiting for Postgres to become healthy"
for i in $(seq 1 60); do
  status="$(docker inspect -f '{{.State.Health.Status}}' deploylite-db 2>/dev/null || echo starting)"
  if [ "$status" = "healthy" ]; then
    echo "    Postgres healthy"
    break
  fi
  if [ "$i" = "60" ]; then
    echo "ERROR: Postgres did not become healthy in time" >&2
    docker compose logs db | tail -40 >&2 || true
    exit 1
  fi
  sleep 1
done

echo "==> [2/4] building orchestrator (go build -o bin/deploylite ./cmd/deploylite)"
go build -o "$ROOT/bin/deploylite" ./cmd/deploylite

echo "==> [3/4] starting orchestrator in background on :$PORT"
# Kill any stale instance first.
if [ -f "$OUT_DIR/server.pid" ]; then
  OLD_PID="$(cat "$OUT_DIR/server.pid" 2>/dev/null || true)"
  if [ -n "${OLD_PID:-}" ] && kill -0 "$OLD_PID" 2>/dev/null; then
    echo "    stopping stale orchestrator (pid $OLD_PID)"
    kill "$OLD_PID" 2>/dev/null || true
    sleep 1
  fi
fi

nohup "$ROOT/bin/deploylite" >"$OUT_DIR/server.log" 2>&1 &
SERVER_PID=$!
echo "$SERVER_PID" >"$OUT_DIR/server.pid"
echo "    orchestrator pid $SERVER_PID (logs: $OUT_DIR/server.log)"

echo "==> [4/4] waiting for /healthz on :$PORT"
for i in $(seq 1 60); do
  if curl -fsS "http://127.0.0.1:$PORT/healthz" >/dev/null 2>&1; then
    echo "    /healthz is up"
    echo "==> DeployLite is up:  http://127.0.0.1:$PORT/"
    exit 0
  fi
  if ! kill -0 "$SERVER_PID" 2>/dev/null; then
    echo "ERROR: orchestrator exited early; last logs:" >&2
    tail -40 "$OUT_DIR/server.log" >&2 || true
    exit 1
  fi
  sleep 1
done

echo "ERROR: /healthz did not come up in time; last logs:" >&2
tail -40 "$OUT_DIR/server.log" >&2 || true
exit 1
