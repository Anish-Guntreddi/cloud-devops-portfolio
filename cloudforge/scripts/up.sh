#!/usr/bin/env bash
# up.sh — bring up the CloudForge / LinkForge stack on a local kind cluster.
#
# Steps:
#   1. create the kind cluster (idempotent)
#   2. install ingress-nginx and wait for it
#   3. build the api/worker/web images and load them into kind
#   4. helm upgrade --install the chart
#   5. print the resulting pods/services/ingress
set -euo pipefail

CLUSTER="cloudforge"
NAMESPACE="linkforge"
RELEASE="linkforge"

# Resolve paths relative to this script so it runs from anywhere.
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
CHART_DIR="${ROOT_DIR}/charts/linkforge"
APP_DIR="${ROOT_DIR}/app"
KIND_CONFIG="${ROOT_DIR}/kind/kind-config.yaml"

INGRESS_MANIFEST="https://raw.githubusercontent.com/kubernetes/ingress-nginx/main/deploy/static/provider/kind/deploy.yaml"

API_IMAGE="linkforge-api:dev"
WORKER_IMAGE="linkforge-worker:dev"
WEB_IMAGE="linkforge-web:dev"

log() { printf '\n\033[1;34m==>\033[0m %s\n' "$*"; }

# --- 1. kind cluster ---------------------------------------------------------
if kind get clusters 2>/dev/null | grep -qx "${CLUSTER}"; then
  log "kind cluster '${CLUSTER}' already exists — skipping create"
else
  log "Creating kind cluster '${CLUSTER}'"
  kind create cluster --name "${CLUSTER}" --config "${KIND_CONFIG}"
fi

# Make sure kubectl talks to this cluster.
kubectl config use-context "kind-${CLUSTER}" >/dev/null

# --- 2. ingress-nginx --------------------------------------------------------
log "Installing ingress-nginx (kind provider manifest)"
kubectl apply -f "${INGRESS_MANIFEST}"

log "Waiting for ingress-nginx controller to be Ready"
# Wait for the controller deployment to exist, then use rollout status. This
# avoids the "no matching resources found" race that `kubectl wait pod
# --selector` hits if it runs before the pod is registered.
for _ in $(seq 1 30); do
  kubectl -n ingress-nginx get deploy ingress-nginx-controller >/dev/null 2>&1 && break
  sleep 2
done
kubectl -n ingress-nginx rollout status deployment/ingress-nginx-controller --timeout=180s
# Make sure the admission webhook setup jobs finished, so Ingress objects aren't rejected.
kubectl -n ingress-nginx wait --for=condition=complete job --all --timeout=120s 2>/dev/null || true

# --- 3. build + load images --------------------------------------------------
log "Building images"
docker build -t "${API_IMAGE}"    -f "${APP_DIR}/Dockerfile.api"    "${APP_DIR}"
docker build -t "${WORKER_IMAGE}" -f "${APP_DIR}/Dockerfile.worker" "${APP_DIR}"
docker build -t "${WEB_IMAGE}"    -f "${APP_DIR}/web/Dockerfile"    "${APP_DIR}/web"

log "Loading images into kind cluster '${CLUSTER}'"
kind load docker-image "${API_IMAGE}"    --name "${CLUSTER}"
kind load docker-image "${WORKER_IMAGE}" --name "${CLUSTER}"
kind load docker-image "${WEB_IMAGE}"    --name "${CLUSTER}"

# --- 4. helm install ---------------------------------------------------------
log "Deploying LinkForge with Helm"
# Use IfNotPresent (the chart default), NOT Never: the three app images are
# kind-loaded so they are "present" and won't be pulled, while the upstream
# images (postgres/redis/prometheus/grafana) are pulled from the registry.
# A global Never would make those upstream images fail with ErrImageNeverPull.
helm upgrade --install "${RELEASE}" "${CHART_DIR}" \
  --namespace "${NAMESPACE}" --create-namespace \
  --set imagePullPolicy=IfNotPresent \
  --set api.image.repository=linkforge-api    --set api.image.tag=dev \
  --set worker.image.repository=linkforge-worker --set worker.image.tag=dev \
  --set web.image.repository=linkforge-web    --set web.image.tag=dev \
  --wait --timeout 300s

# --- 5. summary --------------------------------------------------------------
log "Deployment summary (namespace: ${NAMESPACE})"
kubectl get pods,svc,ingress -n "${NAMESPACE}"

log "Up complete. Run scripts/verify.sh to check the gate."
