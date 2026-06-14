<h1 align="center">Cloud / DevOps Portfolio</h1>

<p align="center">
  <strong>Three production-shaped platform projects — built to be operated, not just demoed.</strong><br/>
  Observability · Kubernetes orchestration · Push-to-deploy CI/CD
</p>

<p align="center">
  <a href="https://anish-guntreddi.github.io/cloud-devops-portfolio/">🌐 Portfolio showcase site</a>
</p>

---

These projects prove the difference between *"builds apps"* and *"ships and runs systems."* Each one
comes up from a clean state with **one command**, exposes **health/readiness checks**, demonstrates a
real **operational scenario** (observe a metric, fire an alert, roll a deploy back), and is gated by a
`scripts/verify.sh` that **exits non-zero unless the scenario actually works**.

> The verification gate is the point. Anyone can write a `docker-compose.yml`. The signal that matters
> is a script that drives the system into the state the README promises and *asserts* it got there.

## The three projects

| Project | What it is | The gate that proves it |
|---|---|---|
| **[ObserveKit](./observekit)** | Full observability stack — metrics, logs, **and** traces from an instrumented service, wired through an OpenTelemetry Collector into Prometheus + Loki + Tempo + Grafana, with Alertmanager. | `verify.sh` drives traffic, asserts a metric/log/trace for the same request exist, then forces an error spike and asserts the **`HighErrorRate` alert fires** in Prometheus *and* reaches Alertmanager. |
| **[CloudForge](./cloudforge)** | A 3-tier app (**LinkForge** URL shortener: `api` + `worker` + `web`, backed by Postgres + Redis) deployed to **Kubernetes** via a Helm chart, with Ingress, liveness/readiness probes, resource limits, and Prometheus/Grafana monitoring. | `up.sh` spins a `kind` cluster, builds + loads images, `helm install`s; `verify.sh` asserts **every pod reaches Ready**, the app answers **through the Ingress**, and Prometheus is scraping the workloads. |
| **[DeployLite](./deploylite)** | A mini push-to-deploy platform: GitHub **webhook → build queue → `docker build` → health-gated deploy → status**, with **rollback** and a live **SSE log viewer** + dashboard. | `verify.sh` simulates a webhook → real image build + deploy of a bundled sample app → asserts the live version; forces a **bad deploy** (health check fails → *not* promoted); **rolls back** and asserts the prior version is restored. |

## Quick start

```bash
# Each project is self-contained. From the repo root:
cd observekit  && make up && make verify && make down   # ~3-4 min, needs Docker
cd cloudforge  && make up && make verify && make down   # ~5-7 min, needs Docker + kind
cd deploylite  && make up && make verify && make down   # ~3-4 min, needs Docker
```

Every `verify.sh` prints a green checklist and exits `0` only when all gates pass.

## Why these three, in this order

Observability first (the lens you point at everything else) → Kubernetes deployment (instrumented by
the same patterns) → CI/CD (the layer that ships to it). Backend/data/devops share a Docker + Postgres
spine; the observability conventions established in ObserveKit reappear in CloudForge's monitoring stack.

## Repo layout

```
cloud-devops-portfolio/
├── observekit/     # observability stack + instrumented demo service
├── cloudforge/     # Helm chart + LinkForge app + kind bring-up + monitoring
├── deploylite/     # CI/CD orchestrator (Go) + bundled sample app + dashboard
├── docs/           # the GitHub Pages portfolio site
├── CONVENTIONS.md  # shared versions + the verification-gate philosophy
└── LICENSE
```

## Tooling assumed

Docker + Docker Compose · `kind` + `kubectl` + `helm` (CloudForge only) · `curl` + `jq`. Versions are
pinned in [`CONVENTIONS.md`](./CONVENTIONS.md).

---

<p align="center"><sub>Built by Anish Guntreddi · MIT licensed</sub></p>
