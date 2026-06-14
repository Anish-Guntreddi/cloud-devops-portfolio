# LinkForge Runbook

This runbook documents the operational scenario that `scripts/verify.sh` proves:
**deploy a 3-tier app to Kubernetes via Helm, route public traffic through an
Ingress, and observe it with in-cluster Prometheus + Grafana.**

## Architecture

```
                    ┌──────────────────────────── kind cluster (cloudforge) ───────────────────────────┐
                    │                                                                                  │
 host :80  ───►  ingress-nginx  ──►  Service linkforge-web  ──►  web pods (nginx:1.27)                 │
 (linkforge.local)                                                │   ├─ serves static UI (/)           │
                    │                                              │   ├─ proxy_pass /api  ─┐            │
                    │                                              │   └─ proxy_pass /r    ─┤            │
                    │                                                                       ▼            │
                    │                                          Service linkforge-api  ──► api pods (Go)  │
                    │                                                  ├─ POST /api/links (INSERT)       │
                    │                                                  ├─ GET  /api/links (SELECT)       │
                    │                                                  ├─ GET  /r/{code} (302 + INCR)    │
                    │                                                  ├─ /healthz /readyz /metrics      │
                    │                                            ┌─────┴───────────┐                     │
                    │                                            ▼                 ▼                     │
                    │                              Postgres (StatefulSet)   Redis (Deployment)           │
                    │                              links(code,url,clicks)   clicks:{code} counters       │
                    │                                            ▲                 ▲                     │
                    │                                            │   every 5s      │ SCAN + GETDEL       │
                    │                                            └──── worker pod (Go) ─────────────────┘│
                    │                                                  └─ /healthz /readyz /metrics      │
                    │                                                                                    │
                    │   Monitoring (monitoring.enabled=true):                                            │
                    │     Prometheus  ── scrapes api/worker /metrics (static + pod-annotation discovery) │
                    │     Grafana     ── provisioned datasource + "LinkForge Overview" dashboard         │
                    └──────────────────────────────────────────────────────────────────────────────────┘
```

- **Three tiers:** `web` (nginx static UI + reverse proxy), `api` (Go HTTP), `worker` (Go drainer).
- **State:** Postgres (durable links + click totals), Redis (hot per-code click counters).
- **Click pipeline:** the api increments `clicks:{code}` in Redis on every redirect; the
  worker drains those counters into Postgres every 5s using `GETDEL` so counts are never
  double-applied and a crash mid-flush re-queues the count.

## One-command lifecycle

```bash
make up        # create kind cluster, install ingress-nginx, build+load images, helm install
make verify    # run the gate (rollout + ingress smoke + monitoring)
make logs      # tail api/worker/web logs
make down      # delete the kind cluster
```

Add a hosts entry (or rely on `curl --resolve`, which the gate uses):

```
127.0.0.1   linkforge.local
```

## The gate (`scripts/verify.sh`)

The gate is the loop terminator — it is the concrete signal that the deploy is actually
healthy, not just plausible-looking. It checks three things and exits non-zero on any failure:

1. **Rollout / readiness.**
   `kubectl wait --for=condition=Available deployment --all` plus
   `kubectl rollout status statefulset/linkforge-postgres`, and asserts every pod is `Ready`.
2. **Ingress smoke.** Through `http://linkforge.local/` (resolved to 127.0.0.1):
   - `GET /healthz` → `200`
   - `POST /api/links {"url":...}` → returns a `code`
   - `GET /api/links` → list contains that `code`
   - `GET /r/{code}` → `302` with a `Location` header
3. **Monitoring.** Port-forwards the Prometheus Service, queries `up`, and asserts at least
   one LinkForge target (`job="linkforge"` / `component=api|worker`) reports `up == 1`.

## Common operational tasks

### Observe the system in Grafana
```bash
kubectl -n linkforge port-forward svc/linkforge-grafana 3000:3000
# open http://localhost:3000  (admin / admin, or anonymous Viewer)
# dashboard: "LinkForge Overview" — redirect rate, links created, API up, pod restarts, clicks flushed
```

### Inspect Prometheus targets/queries
```bash
kubectl -n linkforge port-forward svc/linkforge-prometheus 9090:9090
# http://localhost:9090/targets   — confirm linkforge api/worker are UP
# example queries:
#   sum(rate(linkforge_redirects_total[1m]))
#   sum(linkforge_links_created_total)
#   sum(linkforge_clicks_flushed_total)
```

### A pod is CrashLooping / not Ready
```bash
kubectl -n linkforge get pods
kubectl -n linkforge describe pod <pod>
kubectl -n linkforge logs <pod> --previous
```
- **api/worker stuck Not Ready:** `readyz` requires both Postgres and Redis to ping. Check
  `kubectl -n linkforge get pods -l app.kubernetes.io/component=postgres` and `...=redis`.
  Both binaries retry their connections with backoff, so transient ordering resolves itself.
- **Postgres not Ready:** check the PVC bound (`kubectl -n linkforge get pvc`) and that
  `pg_isready` passes inside the pod.

### Click counts look stale
The worker flushes every 5s; a redirect's count appears in `GET /api/links` within ~5s.
If counts never advance, check the worker logs (`make logs`) for `getdel`/`add clicks` errors
and confirm Redis is reachable.

### Scale the stateless tiers
```bash
helm upgrade linkforge charts/linkforge -n linkforge \
  --reuse-values --set api.replicaCount=3 --set web.replicaCount=3
```

### Roll back a bad release
```bash
helm history linkforge -n linkforge
helm rollback linkforge <REVISION> -n linkforge
```

## Security note

This stack is intended for a **local kind cluster only**, not production:

- Database credentials default to `linkforge/linkforge` and live in a chart-rendered Secret
  with plaintext `stringData`; Grafana ships with `admin/admin` and anonymous Viewer access.
  Rotate/override all of these (`--set database.password=...`, `--set monitoring.grafana.adminPassword=...`)
  before any shared environment, and source them from a real secret manager in production.
- Prometheus RBAC is a `ClusterRole` granting read (`get/list/watch`) on pods/endpoints/services
  for pod discovery — read-only, but cluster-wide.
- The Ingress is plain HTTP on `linkforge.local`; there is no TLS. The app and worker containers
  run as non-root with `readOnlyRootFilesystem`, dropped capabilities, and resource limits, but
  there are no NetworkPolicies isolating tiers in this local profile.
- Postgres uses an `emptyDir`-free PVC sized at 1Gi with no backups; data is disposable and is
  destroyed by `make down`.
