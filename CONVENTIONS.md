# Shared Conventions

These conventions are shared across all three projects so the monorepo reads as one
coherent body of work. Pinned versions keep local bring-up reproducible.

## Pinned image versions

| Component | Image:tag |
|---|---|
| Grafana | `grafana/grafana:11.5.0` |
| Prometheus | `prom/prometheus:v3.1.0` |
| Alertmanager | `prom/alertmanager:v0.28.0` |
| Loki | `grafana/loki:3.3.2` |
| Tempo | `grafana/tempo:2.7.0` |
| OpenTelemetry Collector (contrib) | `otel/opentelemetry-collector-contrib:0.119.0` |
| Blackbox exporter | `prom/blackbox-exporter:v0.25.0` |
| Postgres | `postgres:16-alpine` |
| Redis | `redis:7-alpine` |
| Python base | `python:3.12-slim` |
| Go base (build) | `golang:1.23` |
| Runtime base (Go) | `gcr.io/distroless/static-debian12` |
| nginx | `nginx:1.27-alpine` |
| kind node | default for kind v0.30 (k8s v1.31) |

## Conventions

- **One command up, one command down.** Every project ships `scripts/up.sh`,
  `scripts/verify.sh`, and `scripts/down.sh`. `verify.sh` exits non-zero on any failed gate.
- **Health endpoints.** HTTP services expose `/healthz` (liveness) and `/readyz` (readiness).
- **Structured logs.** JSON logs to stdout; correlation IDs / trace IDs where applicable.
- **Make targets.** Each project has a `Makefile` wrapping the scripts (`make up`, `make verify`, `make down`).
- **Runbooks.** Every project has a `RUNBOOK.md` documenting the operational scenario the gate proves.

## The verification-gate philosophy

Each project is "done" only when `scripts/verify.sh` is green from a clean state. The gate is
the loop terminator — a concrete signal (a passing probe, a firing alert, a restored version)
that the work is actually complete, not just plausible-looking.
