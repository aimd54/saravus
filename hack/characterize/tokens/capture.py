# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
"""Appends one line per request to a file: the engine the path names, the
Authorization header, and the event's type, job and run. The tokens it sees
are dummy strings; it answers 201 to every request."""

import json
import sys
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from threading import Lock

out, lock = open(sys.argv[1], "a", buffering=1), Lock()


class Capture(BaseHTTPRequestHandler):
    def do_POST(self):
        event = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        line = {
            "received": datetime.now(timezone.utc).isoformat(timespec="milliseconds"),
            "engine": self.path.split("/")[1],
            "authorization": self.headers["Authorization"],
            "type": event["eventType"],
            "job": event["job"]["name"],
            "run": event["run"]["runId"],
        }
        with lock:
            out.write(json.dumps(line) + "\n")
        self.send_response(201)
        self.send_header("Content-Length", "0")
        self.end_headers()

    def log_message(self, *args):
        pass


ThreadingHTTPServer(("", 5000), Capture).serve_forever()
