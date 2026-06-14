# CloudForge — LinkForge on Kubernetes

CloudForge deploys **LinkForge**, a small URL shortener, as a 3-tier application on a local
[kind](https://kind.sigs.k8s.io/) Kubernetes cluster via a single Helm chart — complete with
an Ingress, liveness/readiness probes, resource limits, and lightweight in-cluster
**Prometheus + Grafana** monitoring.

It exists to demonstrate a realistic "app → chart → cluster → observability → gate" loop that
you can stand up and tear down with one command each.

## Architecture

Three tiers plus state and monitoring, all in one namespace (`linkforge`):

| Component | Tech | Role |
|---|---|---|
| **web** | `nginx:1.27-alpine` | Serves the static UI and reverse-proxies `/api` and `/r` to the api. The Ingress routes here. |
| **api** | Go 1.23 (distroless, non-root) | Creates/lists short links, serves `302` redirects, counts clicks in Redis. Exposes `/healthz`, `/readyz`, `/metrics`. |
| **worker** | Go 1.23 (distroless, non-root) | Every 5s drains `clicks:{code}` counters from Redis into Postgres (`GETDEL`). Exposes `/healthz`, `/readyz`, `/metrics`. |
| **postgres** | `postgres:16-alpine` (StatefulSet) | Durable `links(code, url, clicks, …)` table. |
| **redis** | `redis:7-alpine` | Hot per-code click counters. |
| **prometheus** | `prom/prometheus:v3.1.0` | Scrapes api/worker metrics (static + pod-annotation discovery). |
| **grafana** | `grafana/grafana:11.5.0` | Provisioned Prometheus datasource + "LinkForge Overview" dashboard. |

```
host :80 → ingress-nginx → web (nginx) → api (Go) → Postgres + Redis
                                                       ▲
                                          worker (Go) ─┘  (drains click counters every 5s)
```

See [`RUNBOOK.md`](./RUNBOOK.md) for the full diagram and operational scenarios.

### Endpoints (api)

| Method & path | Behaviour |
|---|---|
| `POST /api/links` | Body `{"url":"..."}` → `{"code","short_url"}`, inserts a unique base62 code. |
| `GET /api/links` | Recent links with click counts (JSON). |
| `GET /r/{code}` | `302` redirect to the destination; increments `clicks:{code}` in Redis. |
| `GET /healthz` | Liveness — always `200`. |
| `GET /readyz` | Readiness — `200` only when Postgres **and** Redis ping succeed, else `503`. |
| `GET /metrics` | Prometheus metrics: `linkforge_links_created_total`, `linkforge_redirects_total`, Go/process collectors. |

The worker additionally exports `linkforge_clicks_flushed_total`.

## One-command bring-up

Prerequisites: `docker`, `kind`, `kubectl`, `helm`, `curl`, `jq`.

```bash
make up        # kind cluster + ingress-nginx + build/load images + helm install
make verify    # run the gate
make down      # delete everything
```

`make up`:
1. creates the `cloudforge` kind cluster (control-plane labelled `ingress-ready=true`, host
   ports 80/443 mapped through),
2. installs ingress-nginx (official kind manifest) and waits for the controller,
3. builds `linkforge-api:dev`, `linkforge-worker:dev`, `linkforge-web:dev` and `kind load`s them,
4. `helm upgrade --install`s the chart with `imagePullPolicy=Never` and the dev tags,
5. prints `pods,svc,ingress`.

For host browser access, add to `/etc/hosts`:

```
127.0.0.1   linkforge.local
```

then open <http://linkforge.local/>. (The gate itself uses `curl --resolve`, so this is only
needed for manual browsing.)

## The gate

`scripts/verify.sh` (`make verify`) is the definition of done. It `set -euo pipefail`s, prints
a `PASS`/`FAIL` checklist, and exits non-zero if any gate fails:

1. **Rollout** — all Deployments `Available`, the `linkforge-postgres` StatefulSet rolled out,
   every pod `Ready`.
2. **Ingress smoke** — `GET /healthz` → `200`; `POST /api/links` returns a code; `GET /api/links`
   lists it; `GET /r/{code}` → `302`.
3. **Monitoring** — port-forwards Prometheus, queries `up`, and asserts at least one LinkForge
   target reports `up == 1`.

## Layout

```
cloudforge/
├── app/                      # one Go module: github.com/anish-guntreddi/cloud-devops-portfolio/cloudforge
│   ├── cmd/api/              # HTTP API
│   ├── cmd/worker/           # background click drainer
│   ├── internal/{config,store,cache,httpx,shortcode}/
│   ├── web/                  # nginx static UI + reverse-proxy config + Dockerfile
│   ├── Dockerfile.api        # multi-stage → gcr.io/distroless/static-debian12 (non-root)
│   └── Dockerfile.worker
├── charts/linkforge/         # Helm chart (api/worker/web/postgres/redis + monitoring)
├── kind/kind-config.yaml     # kind cluster (ingress-ready, ports 80/443)
├── scripts/{up,verify,down}.sh
├── Makefile                  # up / verify / down / logs / clean
├── RUNBOOK.md
└── README.md
```

## Configuration

Common Helm overrides (`helm upgrade ... --set key=value`):

| Key | Default | Notes |
|---|---|---|
| `api.replicaCount` / `web.replicaCount` | `2` | Stateless tiers scale freely. |
| `ingress.host` | `linkforge.local` | External hostname. |
| `monitoring.enabled` | `true` | Set `false` to skip Prometheus + Grafana. |
| `database.password` | `linkforge` | **Override for anything shared.** |
| `monitoring.grafana.adminPassword` | `admin` | **Override for anything shared.** |
| `*.resources` | req `50m`/`64Mi`, lim `250m`/`128Mi` | Per-tier requests/limits. |

## Notes & caveats

This is a **local kind profile**, not production: plaintext default credentials, HTTP-only
ingress, disposable Postgres storage, and a cluster-wide read-only Prometheus `ClusterRole`.
See the security note in [`RUNBOOK.md`](./RUNBOOK.md) before reusing any of it elsewhere.
