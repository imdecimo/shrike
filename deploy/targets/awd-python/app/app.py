#!/usr/bin/env python3
"""Demo AWD target: intentionally vulnerable path traversal.

Teams are expected to edit this file over SSH, then run:
    supervisorctl restart web

The checker only checks GET /; /read?path=/flag is the deliberately vulnerable
endpoint used to demonstrate patching.
"""
import os
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import parse_qs, urlparse

PORT = int(os.environ.get("PORT", "8080"))


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        parsed = urlparse(self.path)
        if parsed.path == "/":
            self._send(b"ok\n")
            return
        if parsed.path == "/healthz":
            self._send(b"ok\n")
            return
        if parsed.path == "/read":
            path = parse_qs(parsed.query).get("path", [""])[0]
            try:
                with open(path, "rb") as f:
                    self._send(f.read())
            except OSError as exc:
                self._send(f"read error: {exc}\n".encode(), status=400)
            return
        self._send(b"not found\n", status=404)

    def _send(self, body: bytes, status: int = 200):
        self.send_response(status)
        self.send_header("Content-Type", "text/plain; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, fmt, *args):
        print(f"{self.address_string()} {fmt % args}", flush=True)


if __name__ == "__main__":
    print(f"awd demo listening on :{PORT}", flush=True)
    HTTPServer(("0.0.0.0", PORT), Handler).serve_forever()
