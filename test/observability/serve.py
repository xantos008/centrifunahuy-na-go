"""Replay a pair of real scrapes when the fixture phase changes."""
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

FIXTURES = Path("/scrapes")
FORMATS = {
    "classic": ("prom", "text/plain; version=0.0.4; charset=utf-8"),
    "native": ("pb", "application/vnd.google.protobuf; proto=io.prometheus.client.MetricFamily; encoding=delimited"),
}
BRANDS = ("cedrazeka", "centrifugo")
INSTANCES = ("worker", "state")
ROUTES = {
    f"/{job}/{brand}/{instance}": (job, brand, instance)
    for job in FORMATS
    for brand in BRANDS
    for instance in INSTANCES
}


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        route = ROUTES.get(self.path)
        if route is None:
            self.send_error(404)
            return
        job, brand, instance = route
        phase = (FIXTURES / "phase").read_text().strip()
        if phase not in ("before", "after"):
            self.send_error(503, "Unknown fixture phase")
            return

        encoding, content_type = FORMATS[job]
        if instance == "state":
            # The separate Redis fixture only contributes a scalar lag gauge.
            fixture = f"{brand}.state.{phase}.prom"
            content_type = FORMATS["classic"][1]
        elif job == "native":
            fixture = f"{brand}.native.{phase}.{encoding}"
        else:
            fixture = f"{brand}.{phase}.{encoding}"
        try:
            body = (FIXTURES / fixture).read_bytes()
        except FileNotFoundError:
            self.send_error(503, "Fixture scrape is unavailable")
            return

        self.send_response(200)
        self.send_header("Content-Type", content_type)
        self.end_headers()
        self.wfile.write(body)

    def log_request(self, *args):
        pass


ThreadingHTTPServer(("0.0.0.0", 8080), Handler).serve_forever()
