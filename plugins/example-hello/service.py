#!/usr/bin/env python3
"""Backend service for the example-hello plugin.

Started by the BetterDesk server as a managed plugin service. The server picks
a free loopback port and passes it in BD_PLUGIN_LISTEN; the console reaches this
service through /api/plugins/example-hello/... on the API listener.
"""

import json
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

LISTEN = os.environ.get("BD_PLUGIN_LISTEN", "127.0.0.1:8099")


class Handler(BaseHTTPRequestHandler):
    def _send(self, status, payload):
        body = json.dumps(payload).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path == "/health":
            self._send(200, {"status": "ok"})
        elif self.path == "/ping":
            self._send(
                200,
                {
                    "plugin": os.environ.get("BD_PLUGIN_ID", ""),
                    "name": os.environ.get("BD_PLUGIN_NAME", ""),
                    "version": os.environ.get("BD_PLUGIN_VERSION", ""),
                    "data_dir": os.environ.get("BD_PLUGIN_DATA_DIR", ""),
                    "via": self.headers.get("X-BetterDesk-User", ""),
                    "message": "pong from the plugin service",
                },
            )
        else:
            self._send(404, {"error": "not found"})

    def log_message(self, fmt, *args):
        pass


if __name__ == "__main__":
    host, _, port = LISTEN.rpartition(":")
    server = ThreadingHTTPServer((host or "127.0.0.1", int(port)), Handler)
    print("example-hello service listening on http://{}".format(LISTEN), flush=True)
    server.serve_forever()
