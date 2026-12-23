# Copyright The saravus Authors
# SPDX-License-Identifier: Apache-2.0
"""Tests the provider through OpenLineage's own client, as an engine loads
it: by the class name in the transport's configuration."""

import json
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

from openlineage.client import OpenLineageClient
from openlineage.client.event_v2 import Job, Run, RunEvent, RunState
from openlineage.client.transport.http import create_token_provider

from saravus_openlineage import FileTokenProvider

TYPE = "saravus_openlineage.FileTokenProvider"


class FileTokenProviderTest(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.dir = Path(folder.name)
        self.file = self.dir / "token"
        self.provider = create_token_provider({"type": TYPE, "tokenFile": str(self.file)})

    def refused(self, text):
        with self.assertRaises((OSError, ValueError)) as caught:
            self.provider.get_bearer()
        self.assertIn(text, str(caught.exception))
        return str(caught.exception)

    def test_the_client_loads_it_by_name(self):
        self.assertIsInstance(self.provider, FileTokenProvider)

    def test_gives_the_headers_value(self):
        self.file.write_bytes(b"  a.b.c\r\n")
        self.assertEqual(self.provider.get_bearer(), "Bearer a.b.c")

    def test_reads_the_file_again_for_every_event(self):
        self.file.write_text("first")
        self.assertEqual(self.provider.get_bearer(), "Bearer first")
        self.file.write_text("second")
        self.assertEqual(self.provider.get_bearer(), "Bearer second")

    def test_follows_a_link_that_moved(self):
        for version, token in ("v1", "first"), ("v2", "second"):
            (self.dir / version).mkdir()
            (self.dir / version / "token").write_text(token)
        (self.dir / "data").symlink_to("v1")
        self.file.symlink_to("data/token")
        self.assertEqual(self.provider.get_bearer(), "Bearer first")
        (self.dir / "next").symlink_to("v2")
        (self.dir / "next").replace(self.dir / "data")
        self.assertEqual(self.provider.get_bearer(), "Bearer second")

    def test_refuses_a_missing_file_then_reads_it_once_it_is_back(self):
        self.refused(str(self.file))
        self.file.write_text("back")
        self.assertEqual(self.provider.get_bearer(), "Bearer back")

    def test_refuses_an_empty_file(self):
        for held in "", " \n":
            self.file.write_text(held)
            self.refused(f"the token file {self.file} is empty")

    def test_refuses_what_cannot_be_a_header_without_repeating_it(self):
        for held in b"secret\nsecret", b"secret secret", b"secret\0secret", b"secret\xff":
            self.file.write_bytes(held)
            self.assertNotIn("secret", self.refused("holds more than a token"))

    def test_needs_a_path(self):
        with self.assertRaisesRegex(ValueError, "auth.tokenFile is not set"):
            create_token_provider({"type": TYPE})


class ClientTest(unittest.TestCase):
    """The client sends the token to an HTTP server."""

    def setUp(self):
        received = self.received = []

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self):
                body = self.rfile.read(int(self.headers["Content-Length"]))
                received.append((self.headers["Authorization"], json.loads(body)["eventType"]))
                self.send_response(200)
                self.end_headers()

            def log_message(self, *args):
                pass

        server = HTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        self.url = f"http://127.0.0.1:{server.server_port}"

    def test_sends_nothing_without_a_token(self):
        with tempfile.TemporaryDirectory() as folder:
            file = Path(folder, "token")
            auth = {"type": TYPE, "tokenFile": str(file)}
            client = OpenLineageClient(config={"transport": {"type": "http", "url": self.url, "auth": auth}})
            event = RunEvent(
                eventType=RunState.START,
                eventTime="2026-01-01T00:00:00Z",
                run=Run(runId="01941f29-7c00-7000-8000-000000000000"),
                job=Job(namespace="team-sales", name="job"),
            )
            with self.assertRaises(FileNotFoundError):
                client.emit(event)
            self.assertEqual(self.received, [])
            file.write_text("a.b.c\n")
            client.emit(event)
            self.assertEqual(self.received, [("Bearer a.b.c", "START")])


if __name__ == "__main__":
    unittest.main()
