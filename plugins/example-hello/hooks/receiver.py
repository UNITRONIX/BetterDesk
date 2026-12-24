#!/usr/bin/env python3
"""Local hook receiver for the example-hello plugin.

Run: python hooks/receiver.py
Listens on 127.0.0.1:8787 and prints signed event deliveries from BetterDesk.
Verifies the X-BetterDesk-Signature header with the manifest secret.
"""

import hashlib
import hmac
import json
import os
import time
from http.server import BaseHTTPRequestHandler, HTTPServer

HOST = "127.0.0.1"
PORT = 8787
PATH = "/hooks/example-hello"
SECRET = os.environ.get("EXAMPLE_HELLO_HOOK_SECRET", "example-hello-hook-secret-change-me-0001")
TOLERANCE_SECONDS = 300


def verify(header, body):
    parts = dict(part.split("=", 1) for part in header.split(",") if "=" in part)
    ts = parts.get("t")
    sig = parts.get("v1")
    if not ts or not sig:
        return False
    try:
        if abs(time.time() - int(ts)) > TOLERANCE_SECONDS:
            return False
    except ValueError:
        return False
    signed = ts.encode() + b"." + body
    expected = hmac.new(SECRET.encode(), signed, hashlib.sha256).hexdigest()
    return hmac.compare_digest(expected, sig)


class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        if self.path != PATH:
            self.send_response(404)
            self.end_headers()
            return
        length = int(self.headers.get("Content-Length", "0"))
        body = self.rfile.read(length)
        if not verify(self.headers.get("X-BetterDesk-Signature", ""), body):
            print("rejected: bad signature", flush=True)
            self.send_response(401)
            self.end_headers()
            return
        payload = json.loads(body.decode("utf-8"))
        print(
            "event {event} id={id} data={data}".format(
                event=payload.get("event"),
                id=payload.get("id"),
                data=json.dumps(payload.get("data")),
            ),
            flush=True,
        )
        self.send_response(204)
        self.end_headers()

    def log_message(self, fmt, *args):
        pass


if __name__ == "__main__":
    print("listening on http://{}:{}{}".format(HOST, PORT, PATH), flush=True)
    HTTPServer((HOST, PORT), Handler).serve_forever()
