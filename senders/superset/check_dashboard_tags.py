# Copyright The saravus Authors
# SPDX-License-Identifier: Apache-2.0
"""Checks dashboard_tags.py inside Superset's image, without Superset:
what it tags, and that nothing makes it raise."""

import logging
from unittest import mock

import dashboard_tags
from dashboard_tags import tag_dashboard
from flask import Flask, g
from sqlalchemy.engine.url import make_url

app = Flask(__name__)
TRINO = make_url("trino://superset@trino:8443/lake")


def tags(params=None, uri=TRINO):
    out_uri, out = tag_dashboard(uri, {} if params is None else params, "ada", None, None)
    assert out_uri is uri
    return (out.get("connect_args") or {}).get("client_tags")


def chart(dashboard):
    return {"queries": [{}], "form_data": {"slice_id": 1, "dashboardId": dashboard}}


with app.test_request_context(json=chart(12)):
    assert tags() == ["superset.dashboard=12"]
    assert tags({"connect_args": {"client_tags": ["kept"]}}) == ["kept", "superset.dashboard=12"]
    before = {"connect_args": {"verify": "ca"}}
    tag_dashboard(TRINO, before, "ada", None, None)
    assert before == {"connect_args": {"verify": "ca"}}
    assert tags(uri=make_url("sqlite://")) is None
    # Nothing in the arguments or the logger makes it raise.
    assert tag_dashboard(None, None, None, None, None) == (None, None)
    assert tag_dashboard(TRINO, None, None, None, None) == (TRINO, None)
    with mock.patch.object(logging.Logger, "warning", side_effect=RuntimeError):
        assert tag_dashboard(TRINO, None, None, None, None) == (TRINO, None)
    with mock.patch.object(dashboard_tags, "dashboard_id", side_effect=RuntimeError):
        assert tags() is None
with app.test_request_context(method="POST", data={"form_data": '{"form_data": {"dashboardId": "12"}}'}):
    assert tags() == ["superset.dashboard=12"]
# The log says that a tag is missing, and nothing of what was sent.
with app.test_request_context(json=chart("hunter2")), mock.patch.object(logging.Logger, "handle") as handle:
    assert tags() is None
    (record,) = handle.call_args.args
    logged = logging.Formatter().format(record)
    assert "without its dashboard's tag: ValueError" in logged and "hunter2" not in logged, logged
for body in (chart(None), chart(0), chart(-1), chart(True), chart("12,other"), chart([12]), chart({}), {}, [], None, "x", {"form_data": []}):
    with app.test_request_context(json=body):
        assert tags() is None, body
with app.test_request_context(method="POST", data="{", content_type="application/json"):
    assert tags() is None
with app.test_request_context(method="POST", data={"form_data": "{"}):
    assert tags() is None
with app.app_context():
    assert tags() is None
    g.form_data = chart(12)
    assert tags() == ["superset.dashboard=12"]
assert tags() is None
print("dashboard_tags: every check passed")
