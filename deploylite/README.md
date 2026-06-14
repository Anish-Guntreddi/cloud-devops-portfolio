# DeployLite

A mini **push-to-deploy** platform in a single Go binary: a webhook (or API
call) triggers a build, the image is run as a container, a **health check gates
promotion**, the live version is reachable through a **stable reverse-proxy
URL**, and a **one-click rollback** restores the previous good version. Live
build/deploy logs stream to an HTML dashboard over SSE. Postgres is the status
store.

```
 webhook / API ─▶ build queue ─▶ docker build ─▶ run container ─▶ /health gate ─▶ promote (swap)
                                                                                 └─ on failure: leave previous live
        stable live URL:  /proxy/{app}/*            rollback:  redeploy previous good image
```

## Quickstart

```bash
make up       # start Postgres + orchestrator, wait for /healthz
make verify   # run the end-to-end gate (PASS/FAIL checklist)
make down     # tear everything down (containers + db volume)
```

Then open the dashboard at **http://localhost:9000/**.

> Requires Docker (for Postgres + building/running the sample app), Go 1.23+,
> `curl`, and `jq`. The orchestrator runs on the host so it can reach the Docker
> daemon — see [RUNBOOK.md](./RUNBOOK.md) for the security model and safer
> production alternatives (Kaniko / BuildKit).

## What `make verify` proves

1. Orchestrator `/healthz` is up.
2. **Good deploy v1** becomes live; `/proxy/sample/version` returns `v1`.
3. **Bad deploy v2** (`FAIL_HEALTH=true`) fails its health check and is **not
   promoted** — live stays `v1`.
4. **Good deploy v3** becomes live (`v3`); the old container is swapped out.
5. **Rollback** restores the previous good version (`v1`).
6. **SSE** log stream returns real log lines for a build.

Green from a clean state = the build → health-gated deploy → rollback lifecycle
actually works.

## HTTP API

| Method & path | Purpose |
|---|---|
| `POST /webhook/github` | GitHub push webhook; HMAC-SHA256 validated (`X-Hub-Signature-256`) over the raw body using `WEBHOOK_SECRET`. Enqueues a build+deploy for the matching app. `202`. |
| `POST /api/apps/{app}/deploy` | Trigger a build+deploy. Body `{"commit": "...", "env": {...}}`. `env.FAIL_HEALTH=true` simulates a bad deploy. `202`. |
| `POST /api/apps/{app}/rollback` | Redeploy the previous successful image; promote on health pass. `202`. |
| `GET /api/apps` | List apps. |
| `GET /api/apps/{app}/builds` | Build history. |
| `GET /api/apps/{app}/deploys` | Deploy history. |
| `GET /api/apps/{app}/live` | Current live deploy (version, host port, container). |
| `GET /api/builds/{id}/logs/stream` | SSE stream: replays persisted lines, then live ones. |
| `ANY /proxy/{app}/*` | Reverse proxy to the current live container — a stable URL for the live version. |
| `GET /healthz` / `GET /readyz` | Liveness / readiness (readiness pings Postgres). |
| `GET /` | HTML dashboard (embedded). |

## Configuration (environment)

| Var | Default | Meaning |
|---|---|---|
| `PORT` | `9000` | HTTP listen port. |
| `DATABASE_URL` | — (required) | Postgres DSN/URL for the status store. |
| `WEBHOOK_SECRET` | — (required) | Shared secret for GitHub HMAC validation. |
| `DOCKER_HOST` | (unset) | Optional override passed to docker build/run/inspect. |

## Layout

```
cmd/deploylite/        wires config, store, log bus, queue worker, HTTP server; seeds "sample"
internal/config/       env-based configuration
internal/store/        Postgres (pgx) status store: apps, builds, deploys, build_logs + migrations
internal/logbus/       in-memory pub/sub for log lines (persist + fan out to SSE)
internal/builder/      Builder interface + DockerBuilder (docker build, streams logs)
internal/deployer/     Deployer interface + DockerDeployer (run, inspect port, health-gate, swap)
internal/proxy/        /proxy/{app}/* reverse proxy to the live container
internal/queue/        buffered channel + single worker (build then deploy, sequential)
internal/api/          HTTP handlers, router, SSE, embedded dashboard, webhook HMAC
sample-app/            tiny Go server (:8000) with /health, /version; Dockerfile (distroless)
web/                   dashboard source (mirrored into internal/api/web for go:embed)
scripts/               up.sh, verify.sh, down.sh
```

## Design notes

- **Health-gated promotion is atomic.** A new deploy is started on an ephemeral
  host port and health-checked for ~20s. Only on success is it promoted to
  `live` and the previously live container stopped — in one transaction. On
  failure the new container is removed and the previous live deploy is left
  untouched. The worker is single-threaded, so deploys never race.
- **Rollback is just a redeploy** of the previous good image tag, re-gated on
  health — so a rollback can itself fail safely without breaking the live
  version.
- **Logs are first-class.** Every build/deploy step is appended to the log bus,
  persisted to `build_logs`, and fanned out to SSE subscribers; the dashboard's
  EventSource viewer replays history then follows live.
- **Tests need no Docker.** The queue and API are tested with mock Builder /
  Deployer and an in-memory store fake, covering: bad deploy not promoted,
  swap stops the previous container, rollback skips the build and redeploys the
  prior image, and HMAC signature validation.

See [RUNBOOK.md](./RUNBOOK.md) for operations, troubleshooting, and the Docker
socket security model.
