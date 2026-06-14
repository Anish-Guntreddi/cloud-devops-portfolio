"""ObserveKit demo service — a small FastAPI app instrumented for all three
observability pillars (metrics, logs, traces) plus endpoints designed to be
*driven* into interesting states for demos: latency, errors, nested spans.
"""
from __future__ import annotations

import datetime as _dt
import json
import logging
import random
import time

from fastapi import FastAPI, Request
from fastapi.responses import JSONResponse
from opentelemetry import metrics, trace
from opentelemetry.instrumentation.fastapi import FastAPIInstrumentor
from opentelemetry.instrumentation.logging import LoggingInstrumentor

from .telemetry import setup_telemetry

# Telemetry must be configured before instrumenting the app.
setup_telemetry()
LoggingInstrumentor().instrument(set_logging_format=False)


class JsonFormatter(logging.Formatter):
    """Structured stdout logs that carry the active trace id for correlation."""

    def format(self, record: logging.LogRecord) -> str:
        payload = {
            "ts": _dt.datetime.utcfromtimestamp(record.created).isoformat() + "Z",
            "level": record.levelname,
            "logger": record.name,
            "msg": record.getMessage(),
        }
        for src, dst in (("otelTraceID", "trace_id"), ("otelSpanID", "span_id")):
            value = getattr(record, src, None)
            if value and value != "0" * len(value):
                payload[dst] = value
        return json.dumps(payload)


_stdout = logging.StreamHandler()
_stdout.setFormatter(JsonFormatter())
logging.getLogger().addHandler(_stdout)

log = logging.getLogger("observekit")
tracer = trace.get_tracer("observekit.app")
meter = metrics.get_meter("observekit.app")

# Predictable instrument names -> predictable Prometheus metric names.
request_counter = meter.create_counter(
    "app.http.requests", description="HTTP requests handled", unit=""
)
duration_histogram = meter.create_histogram(
    "app.http.server.duration", description="HTTP server request duration", unit="s"
)

app = FastAPI(title="ObserveKit Demo Service", version="1.0.0")


@app.middleware("http")
async def record_metrics(request: Request, call_next):
    started = time.perf_counter()
    status_code = 500
    try:
        response = await call_next(request)
        status_code = response.status_code
        return response
    finally:
        elapsed = time.perf_counter() - started
        route = request.scope.get("route")
        endpoint = route.path if route is not None else request.url.path
        status_class = "5xx" if status_code >= 500 else "4xx" if status_code >= 400 else "2xx"
        attrs = {"endpoint": endpoint, "status_class": status_class}
        request_counter.add(1, attrs)
        duration_histogram.record(elapsed, attrs)


FastAPIInstrumentor.instrument_app(app, excluded_urls="healthz,readyz")


@app.get("/")
def root():
    return {
        "service": "observekit-demo",
        "description": "Instrumented demo service for the ObserveKit stack.",
        "endpoints": ["/healthz", "/readyz", "/api/work", "/api/slow", "/api/roll", "/api/error"],
    }


@app.get("/healthz")
def healthz():
    return {"status": "ok"}


@app.get("/readyz")
def readyz():
    return {"status": "ready"}


@app.get("/api/work")
def work():
    """Normal request with a small, variable amount of 'compute'."""
    with tracer.start_as_current_span("compute") as span:
        units = random.randint(5, 40)
        time.sleep(units / 1000.0)
        span.set_attribute("work.units", units)
    log.info("handled work request", extra={"units": units})
    return {"ok": True, "units": units}


@app.get("/api/slow")
def slow(ms: int = 1500):
    """Deliberately slow request to populate high-latency histogram buckets."""
    ms = max(0, min(ms, 10000))
    with tracer.start_as_current_span("slow-op") as span:
        span.set_attribute("sleep.ms", ms)
        time.sleep(ms / 1000.0)
    log.info("handled slow request", extra={"slept_ms": ms})
    return {"ok": True, "slept_ms": ms}


@app.get("/api/roll")
def roll():
    """Classic OTel demo: nested spans around a dice roll."""
    with tracer.start_as_current_span("roll"):
        with tracer.start_as_current_span("rng") as span:
            value = random.randint(1, 6)
            span.set_attribute("roll.value", value)
    log.info("rolled dice", extra={"roll": value})
    return {"roll": value}


@app.get("/api/error")
def error(rate: float = 1.0):
    """Returns 500 with probability `rate`. Used to drive the HighErrorRate alert."""
    if random.random() < rate:
        log.error("forced error", extra={"error_rate": rate})
        return JSONResponse(status_code=500, content={"error": "boom"})
    log.info("error endpoint succeeded", extra={"error_rate": rate})
    return {"ok": True}
