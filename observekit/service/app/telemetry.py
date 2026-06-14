"""OpenTelemetry SDK wiring for the ObserveKit demo service.

All three signals are exported over OTLP/HTTP to the collector, which fans them
out to Prometheus (metrics), Loki (logs), and Tempo (traces). Metric and span
names are chosen so the Prometheus translation is predictable:

    counter   app.http.requests          -> app_http_requests_total
    histogram app.http.server.duration/s -> app_http_server_duration_seconds_*

That predictability is what lets the dashboards and the HighErrorRate alert
reference stable metric names instead of churning OTel semconv names.
"""
from __future__ import annotations

import logging
import os

from opentelemetry import _logs, metrics, trace
from opentelemetry.exporter.otlp.proto.http._log_exporter import OTLPLogExporter
from opentelemetry.exporter.otlp.proto.http.metric_exporter import OTLPMetricExporter
from opentelemetry.exporter.otlp.proto.http.trace_exporter import OTLPSpanExporter
from opentelemetry.sdk._logs import LoggerProvider, LoggingHandler
from opentelemetry.sdk._logs.export import BatchLogRecordProcessor
from opentelemetry.sdk.metrics import MeterProvider
from opentelemetry.sdk.metrics.export import PeriodicExportingMetricReader
from opentelemetry.sdk.metrics.view import ExplicitBucketHistogramAggregation, View
from opentelemetry.sdk.resources import Resource
from opentelemetry.sdk.trace import TracerProvider
from opentelemetry.sdk.trace.export import BatchSpanProcessor

OTLP_ENDPOINT = os.environ.get("OTEL_EXPORTER_OTLP_ENDPOINT", "http://otel-collector:4318").rstrip("/")
SERVICE_NAME = os.environ.get("OTEL_SERVICE_NAME", "observekit-demo")

# Latency buckets in SECONDS (the SDK defaults are tuned for milliseconds and
# would be useless for a seconds-unit histogram).
LATENCY_BUCKETS = [0.005, 0.01, 0.025, 0.05, 0.075, 0.1, 0.25, 0.5, 0.75, 1, 2.5, 5, 7.5, 10]

_RESOURCE = Resource.create(
    {
        "service.name": SERVICE_NAME,
        "service.version": "1.0.0",
        "deployment.environment": "demo",
    }
)


def setup_telemetry() -> None:
    """Configure trace/metric/log providers + an OTLP-exporting log handler."""
    # ---- Traces ----
    tracer_provider = TracerProvider(resource=_RESOURCE)
    tracer_provider.add_span_processor(
        BatchSpanProcessor(OTLPSpanExporter(endpoint=f"{OTLP_ENDPOINT}/v1/traces"))
    )
    trace.set_tracer_provider(tracer_provider)

    # ---- Metrics ----
    reader = PeriodicExportingMetricReader(
        OTLPMetricExporter(endpoint=f"{OTLP_ENDPOINT}/v1/metrics"),
        export_interval_millis=5000,
    )
    latency_view = View(
        instrument_name="app.http.server.duration",
        aggregation=ExplicitBucketHistogramAggregation(LATENCY_BUCKETS),
    )
    meter_provider = MeterProvider(
        resource=_RESOURCE, metric_readers=[reader], views=[latency_view]
    )
    metrics.set_meter_provider(meter_provider)

    # ---- Logs ----
    logger_provider = LoggerProvider(resource=_RESOURCE)
    logger_provider.add_log_record_processor(
        BatchLogRecordProcessor(OTLPLogExporter(endpoint=f"{OTLP_ENDPOINT}/v1/logs"))
    )
    _logs.set_logger_provider(logger_provider)

    otel_handler = LoggingHandler(level=logging.INFO, logger_provider=logger_provider)
    root = logging.getLogger()
    root.addHandler(otel_handler)
    root.setLevel(logging.INFO)
