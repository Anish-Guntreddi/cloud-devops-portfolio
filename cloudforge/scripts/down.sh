#!/usr/bin/env bash
# down.sh — tear down the CloudForge / LinkForge kind cluster.
set -euo pipefail

CLUSTER="cloudforge"

log() { printf '\n\033[1;34m==>\033[0m %s\n' "$*"; }

if kind get clusters 2>/dev/null | grep -qx "${CLUSTER}"; then
  log "Deleting kind cluster '${CLUSTER}'"
  kind delete cluster --name "${CLUSTER}"
  log "Cluster deleted."
else
  log "kind cluster '${CLUSTER}' not found — nothing to do."
fi
