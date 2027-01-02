# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
"""Stands in for intake while it fails. The file DIR/fault holds
"NAME KIND SECONDS": from the first request after it changes, KIND's
failure lasts SECONDS, then requests are accepted again. KIND is 503 or
429, answered with Retry-After: 5; refused, where nothing listens on the
port; hang, where a request is read and never answered; or slow, where it
is accepted after 3 seconds. Each attempt is one line of
DIR/attempts.ndjson, which says whether it carried a token."""

import json
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from threading import Lock, Thread

folder, port = Path(sys.argv[1]), int(sys.argv[2])
attempts, lock = open(folder / "attempts.ndjson", "a", buffering=1), Lock()
fault = {"name": "none", "kind": "none", "seconds": 0.0, "since": None}


def note(status, **event):
    line = {"at": round(time.time(), 1), "fault": fault["name"], "status": status, **event}
    attempts.write(json.dumps(line) + "\n")


def failing():
    """Whether the fault holds now; the first call starts its clock."""
    if fault["kind"] == "none":
        return False
    if fault["since"] is None:
        fault["since"] = time.monotonic()
    return time.monotonic() - fault["since"] < fault["seconds"]


class Intake(BaseHTTPRequestHandler):
    def do_POST(self):
        event = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        with lock:
            kind = fault["kind"] if failing() else "none"
            status = {"none": 200, "slow": 200, "hang": "hung"}.get(kind) or int(kind)
            note(status, token="Authorization" in self.headers, type=event["eventType"], job=event["job"]["name"], run=event["run"]["runId"], time=event["eventTime"])
        if kind == "hang":
            time.sleep(60)  # longer than any client waits
            return
        if kind == "slow":
            time.sleep(3)
        self.send_response(status)
        if status != 200:
            self.send_header("Retry-After", "5")
        self.send_header("Content-Length", "0")
        self.end_headers()

    def log_message(self, *args):
        pass


class Server(ThreadingHTTPServer):
    daemon_threads = True


def listen():
    server = Server(("127.0.0.1", port), Intake)
    Thread(target=server.serve_forever, args=(0.05,), daemon=True).start()
    return server


def refusals():
    """Connections, by any process, that this network namespace has
    failed to open."""
    names, values = (line.split() for line in open("/proc/net/snmp") if line.startswith("Tcp:"))
    return int(values[names.index("AttemptFails")])


server, seen = listen(), ""
while True:
    text = (folder / "fault").read_text().strip() if (folder / "fault").exists() else ""
    if text != seen and text:
        seen = text
        name, kind, seconds = text.split()
        with lock:
            fault.update(name=name, kind=kind, seconds=float(seconds), since=None)
        if kind == "refused":
            server.shutdown()
            server.server_close()
            server, before = None, refusals()
        (folder / "armed").write_text(name)
    if server is None:
        for _ in range((now := refusals()) - before):
            with lock:
                failing()
                note("refused")
        before = now
        if fault["since"] is not None and not failing():
            server = listen()
    time.sleep(0.05)
