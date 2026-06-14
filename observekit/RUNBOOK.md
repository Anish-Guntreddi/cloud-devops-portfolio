# ObserveKit Runbook

Operational scenarios for the ObserveKit stack. "Done"/healthy = `make up` brings every component
green and `make verify` passes from a clean state.

## Bring-up

```bash
make up
```

`up.sh` builds the demo service + alert-sink images, starts all 9 services, and polls each readiness
endpoint (`/-/ready`, `/ready`, `/api/health`, `/healthz`) before declaring success. If any component
never becomes ready, the script prints which URL failed.

## Scenario 1 — Observe a request across all three pillars

1. `make traffic` (or hit `http://localhost:28080/api/work` a few times).
2. In Grafana (`http://localhost:23000`), open *ObserveKit — Service Overview*:
   - **Request rate / latency / error rate** panels move (Prometheus).
   - **Logs (Loki)** panel shows JSON log lines, each with a `trace_id`.
   - **Recent traces (Tempo)** panel lists traces for `observekit-demo`.
3. Click a trace id in a log line to jump to the trace (trace↔log correlation).

## Scenario 2 — Fire an alert

1. Drive errors: `curl 'http://localhost:28080/api/error?rate=1'` in a loop (or just run `make verify`,
   which does this in step 7).
2. Within ~30–60s the `HighErrorRate` rule transitions `pending → firing`:
   - Prometheus → Alerts tab (`http://localhost:29090/alerts`) shows it **firing**.
   - Alertmanager (`http://localhost:29093`) shows the active alert.
   - The webhook sink recorded delivery: `curl -s http://localhost:29094/alerts | jq`.
3. Stop the error traffic; the alert resolves after the rate decays.

> The rule uses `for: 30s` so the demo proves quickly. Production would use `for: 5m`. The threshold is
> a 5xx ratio > 20% over a 1-minute window.

## Scenario 3 — Uptime

`blackbox-exporter` probes the service `/healthz` every scrape. The **Uptime** panel reads
`probe_success` (1 = UP). Stop the service (`docker compose stop service`) and within ~30s the
`ServiceProbeDown` alert fires and the panel flips to DOWN. `docker compose start service` recovers it.

## Teardown

```bash
make down   # docker compose down -v
```

## Troubleshooting

| Symptom | Likely cause / fix |
|---|---|
| No metrics in Prometheus | Collector not receiving OTLP. Check `docker compose logs otel-collector`; confirm the service env `OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector:4318`. |
| No logs in Loki | Loki OTLP ingest. Check `docker compose logs loki`; the Collector exports to `http://loki:3100/otlp`. |
| No traces in Tempo | Tempo OTLP gRPC receiver on `:4317`. Check `docker compose logs tempo`. Recent traces are searchable from the ingester within a few seconds. |
| Alert never fires | Ensure sustained error traffic; check the rule at `http://localhost:29090/rules` and that Prometheus targets are `up` at `http://localhost:29090/targets`. |
| Grafana dashboard empty | Datasources are provisioned by UID (`prometheus`/`loki`/`tempo`). Check *Connections → Data sources* in Grafana. |

## Security / scope note

This is a local, single-host demo: Grafana runs with anonymous admin and no TLS. It is **not**
production-hardened — production would add auth, TLS, persistent/remote storage (e.g. Mimir/Loki on
object storage), and SLO burn-rate alerting. Those are explicitly out of v1 scope.
