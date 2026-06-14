# DeployLite — RUNBOOK

DeployLite is a mini push-to-deploy platform: a webhook (or API call) triggers a
build, the built image is run as a container, a health check gates promotion,
and the live version is reachable through a stable reverse-proxy URL. Failed
deploys never replace the running version, and a one-click rollback restores the
previous good version.

```
 webhook / API ──▶ build queue ──▶ docker build ──▶ run container ──▶ /health gate
                                                                          │
                                       promote live (swap) ◀── healthy ───┤
                                       leave previous live ◀── unhealthy ──┘
                                                  │
                       stable URL  /proxy/{app}/* ┘     rollback ──▶ redeploy previous good image
```

Postgres is the status store (apps, builds, deploys, build logs). The
orchestrator emits JSON logs to stdout and exposes `/healthz` and `/readyz`.

---

## The operational scenario the gate proves

`scripts/verify.sh` is the loop terminator. From a clean `up`, it walks the full
lifecycle and prints a PASS/FAIL checklist:

1. **Liveness** — orchestrator `/healthz` returns `200 {"status":"ok"}`.
2. **Good deploy v1** — `POST /api/apps/sample/deploy {"commit":"v1"}`. The build
   reaches `success`, the deploy reaches `live`, `GET /api/apps/sample/live`
   reports `version=v1`, and the proxied `GET /proxy/sample/version` returns
   `v1`.
3. **Bad deploy v2** — `POST .../deploy {"commit":"v2","env":{"FAIL_HEALTH":"true"}}`.
   The sample app returns `503` from `/health`, so the deploy reaches `failed`.
   Crucially, `live` is **still v1** — the bad version was never promoted and the
   previous container was never touched. `/proxy/sample/version` still returns
   `v1`.
4. **Good deploy v3** — deploys cleanly and becomes `live` (== v3); the old v1
   container is stopped as part of the swap.
5. **Rollback** — `POST /api/apps/sample/rollback` redeploys the previous good
   image (v1) and, on a passing health check, promotes it. `live` returns to
   `v1` and the proxied version matches.
6. **Live logs** — the SSE endpoint `GET /api/builds/{id}/logs/stream` replays
   persisted log lines and streams live ones; the gate asserts at least one
   non-empty line for the v1 build.

A green checklist means the build → health-gated deploy → rollback machinery
actually works, not merely that it looks plausible.

---

## Day-2 operations

### Bring up / tear down
```bash
make up       # postgres + orchestrator, waits for /healthz
make verify   # the gate
make down     # stop orchestrator, remove deploy containers, drop db + volume
make logs     # tail orchestrator log (.verify-out/server.log)
```

### Trigger a deploy by hand
```bash
curl -fsS -X POST localhost:9000/api/apps/sample/deploy \
  -H 'Content-Type: application/json' -d '{"commit":"v42"}'
```

### Trigger via GitHub webhook (HMAC)
```bash
SECRET=deploylite-dev-secret
BODY='{"repository":{"name":"sample"},"ref":"refs/heads/main","after":"v99"}'
SIG="sha256=$(printf '%s' "$BODY" | openssl dgst -sha256 -hmac "$SECRET" | sed 's/^.* //')"
curl -fsS -X POST localhost:9000/webhook/github \
  -H "X-GitHub-Event: push" -H "X-Hub-Signature-256: $SIG" \
  -H 'Content-Type: application/json' -d "$BODY"
```
The signature is verified with a constant-time HMAC-SHA256 compare over the raw
body. An invalid signature is rejected with `401` **before** any work is done.

### Roll back
```bash
curl -fsS -X POST localhost:9000/api/apps/sample/rollback
```

### Inspect state
```bash
curl -s localhost:9000/api/apps                  | jq
curl -s localhost:9000/api/apps/sample/builds    | jq
curl -s localhost:9000/api/apps/sample/deploys   | jq
curl -s localhost:9000/api/apps/sample/live      | jq
curl -s localhost:9000/proxy/sample/version      | jq   # stable live URL
```

### Dashboard
Open `http://localhost:9000/` — lists apps, recent builds/deploys with status,
current live version, deploy/rollback buttons, and a live log viewer
(EventSource → the SSE endpoint).

---

## Troubleshooting

| Symptom | Likely cause / fix |
|---|---|
| `up.sh` hangs waiting for Postgres | Docker not running, or port `5433` taken. `docker compose logs db`. |
| Orchestrator exits immediately | Missing `DATABASE_URL`/`WEBHOOK_SECRET`. Check `.verify-out/server.log` (JSON). |
| Deploy stuck in `deploying` | Image `/health` never returns 200 within ~20s. Check the build's SSE logs; the deploy will end `failed` and the new container is removed. |
| `/proxy/{app}` returns 503 | No live deploy yet, or the live container's host port is gone. Check `/api/apps/{app}/live`. |
| Leftover containers after a crash | `make down` removes anything labeled `deploylite.app`; or `docker ps -a --filter label=deploylite.app`. |
| Webhook returns 401 | Signature mismatch — confirm `WEBHOOK_SECRET` and that the HMAC is over the exact raw body. |

---

## Security model: mounting / reaching the Docker socket

DeployLite builds images and runs containers, so it needs access to a Docker
daemon. In this setup the orchestrator runs **on the host** and talks to the
host's Docker daemon via the default socket (or `DOCKER_HOST`). That is
deliberate and has real consequences:

- **Access to the Docker daemon is effectively root on the host.** Anyone who can
  reach `docker.sock` can start a privileged container that mounts the host
  filesystem and escalates. Treat the DeployLite API as a privileged control
  plane: do not expose it to untrusted networks, and keep `WEBHOOK_SECRET`
  secret. The HMAC check on `/webhook/github` is the only thing standing between
  an attacker and an arbitrary build/deploy.
- **Running DeployLite itself in a container would mean bind-mounting
  `-v /var/run/docker.sock:/var/run/docker.sock`** — the classic "Docker-out-of-
  Docker" pattern. It works, but it grants that container host-root-equivalent
  power. We avoid baking that into `docker-compose.yml`; compose only runs
  Postgres, and the orchestrator runs on the host where the operator already has
  daemon access.
- **Blast radius.** Deploy containers are published on ephemeral host ports
  (`-p 0:8000`) and labeled `deploylite.app=<app>` so they can be enumerated and
  cleaned up. They run as `nonroot` (distroless). They are still siblings of the
  orchestrator on the same daemon, not nested children — there is no isolation
  boundary between them and the host beyond normal container isolation.

### Safer production alternatives

The socket-mount / host-daemon approach is fine for a local portfolio demo but is
not how you'd build images in production. Prefer **daemonless, unprivileged**
builders:

- **Kaniko** — builds images from a Dockerfile entirely in userspace inside a
  Kubernetes pod or CI job, with **no Docker daemon and no privileged mode**. It
  pushes directly to a registry. This removes the "socket = host root" problem.
- **BuildKit (rootless) / `buildctl`** — Docker's modern build engine can run as a
  rootless daemon with a much smaller attack surface, better caching, and
  concurrent builds. `docker buildx` uses BuildKit under the hood.
- **buildah / podman** — daemonless OCI image building, rootless-friendly.
- **Separate build and deploy planes** — in a real platform, builds run in
  isolated, ephemeral CI runners that only have push access to a registry, and a
  separate deployer (e.g. a Kubernetes controller / Argo Rollouts) performs the
  health-gated rollout. The control plane never holds a raw Docker socket.
- **Health-gated rollouts as a first-class primitive** — the swap-on-healthy /
  leave-previous-on-failure logic here is a hand-rolled version of what
  Kubernetes Deployments (readiness probes + rolling update + `maxUnavailable`)
  and progressive-delivery tools (Argo Rollouts, Flagger) give you for free, with
  automated rollback on failed analysis.

In short: this repo demonstrates the *mechanics* of push-to-deploy with a Docker
socket for clarity; a production system would swap the builder for Kaniko/BuildKit
and the deployer for a Kubernetes-native rollout controller, and would never hand
the control plane root-equivalent daemon access.
