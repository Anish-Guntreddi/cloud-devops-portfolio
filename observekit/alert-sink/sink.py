"""Tiny Alertmanager webhook receiver.

Stores received alerts in memory and exposes them at GET /alerts, so the verify
script can prove end-to-end alert delivery (Prometheus -> Alertmanager -> here).
"""
import json
import os
from http.server import BaseHTTPRequestHandler, HTTPServer

ALERTS: list = []


class Handler(BaseHTTPRequestHandler):
    def _respond(self, code: int, body: dict) -> None:
        encoded = json.dumps(body).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(encoded)))
        self.end_headers()
        self.wfile.write(encoded)

    def do_POST(self) -> None:
        length = int(self.headers.get("Content-Length", 0))
        raw = self.rfile.read(length) if length else b"{}"
        try:
            payload = json.loads(raw)
        except json.JSONDecodeError:
            payload = {"raw": raw.decode("utf-8", "replace")}
        alerts = payload.get("alerts", [])
        ALERTS.extend(alerts)
        print(
            json.dumps(
                {
                    "event": "alert_received",
                    "status": payload.get("status"),
                    "count": len(alerts),
                    "total_stored": len(ALERTS),
                }
            ),
            flush=True,
        )
        self._respond(200, {"ok": True, "stored": len(ALERTS)})

    def do_GET(self) -> None:
        if self.path.startswith("/alerts"):
            self._respond(200, {"count": len(ALERTS), "alerts": ALERTS})
        elif self.path.startswith("/healthz"):
            self._respond(200, {"status": "ok"})
        else:
            self._respond(404, {"error": "not found"})

    def log_message(self, *args) -> None:  # silence default access logging
        return


if __name__ == "__main__":
    port = int(os.environ.get("PORT", "9094"))
    print(json.dumps({"event": "alert_sink_started", "port": port}), flush=True)
    HTTPServer(("0.0.0.0", port), Handler).serve_forever()
