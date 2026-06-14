# ObserveKit — Application Monitoring & Observability

> Collect **metrics, logs, and traces** from an instrumented service, visualize them in Grafana,
> and prove alerting works — all wired through a single OpenTelemetry Collector.

ObserveKit is the observability foundation of this portfolio. A FastAPI demo service is instrumented
with OpenTelemetry for all three pillars; the Collector fans each signal out to the right backend; a
provisioned Grafana dashboard shows request rate, error rate, latency quantiles, uptime, logs, and
traces; and Alertmanager fires on a forced error spike.

## Architecture

```
                                  ┌──────────────► Prometheus ──► Alertmanager ──► alert-sink
                                  │  (metrics, :8889)   ▲                (webhook)
 demo service ──OTLP/HTTP──► OTel Collector            │ scrape
 (FastAPI, :8080)   :4318          │  (logs)            └── blackbox-exporter (uptime probe)
   /api/work                       ├──────────────► Loki
   /api/slow                       │  (traces)
   /api/roll                       └──────────────► Tempo
   /api/error                                          │
                                              Grafana ◄┘ (Prometheus + Loki + Tempo datasources)
```

- **Predictable metric names.** The service emits `app.http.requests` (counter) and
  `app.http.server.duration` (histogram, seconds, explicit buckets), which the Collector's Prometheus
  exporter translates to `app_http_requests_total` and `app_http_server_duration_seconds_*`. Dashboards
  and the alert reference those stable names rather than churning OTel semconv names.
- **Logs carry trace IDs.** `LoggingInstrumentor` injects the active trace id into every log line, so
  logs in Loki correlate to traces in Tempo.

## Quick start

```bash
make up        # build + start everything, wait for readiness  (~2-3 min first run)
make verify    # the gate: proves all 3 pillars + a live alert
make traffic   # optional: continuous load to watch the dashboard move
make down      # tear down (removes volumes)
```

Then open **Grafana → http://localhost:23000** (anonymous admin) and the *ObserveKit — Service Overview*
dashboard.

## Endpoints (demo service)

| Endpoint | Purpose |
|---|---|
| `GET /api/work` | normal request, small variable latency, nested span |
| `GET /api/slow?ms=1500` | populate high-latency histogram buckets |
| `GET /api/roll` | nested spans (classic OTel dice roll) |
| `GET /api/error?rate=1` | returns 500 — used to drive the alert |
| `GET /healthz` `GET /readyz` | liveness / readiness |

## The verification gate

`make verify` exits `0` only after it has, from a running stack:

1. generated traffic and confirmed **`app_http_requests_total`** is scraped by Prometheus,
2. confirmed the **latency histogram** is populated,
3. confirmed **logs** for `service_name="observekit-demo"` are queryable in **Loki**,
4. confirmed a **trace** for the service is queryable in **Tempo**,
5. confirmed the **blackbox uptime probe** reads `1`,
6. forced an error spike and confirmed the **`HighErrorRate` alert reaches `firing`** in Prometheus
   **and** appears in **Alertmanager** (and was delivered to the webhook sink).

See [`RUNBOOK.md`](./RUNBOOK.md) for the operational walkthrough and troubleshooting.

## Pinned versions

Grafana 11.5 · Prometheus v3.1 · Alertmanager v0.28 · Loki 3.3.2 · Tempo 2.7 · OTel Collector
contrib 0.119 · blackbox-exporter v0.25. (See the repo-root `CONVENTIONS.md`.)
