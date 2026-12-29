# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
"""Superset for the listener harness: SQLite, Redis, and a connection
mutator the harness switches through a file."""

import json
import os
import pathlib
from unittest import mock

import dashboard_tags
from flask import g, has_request_context, request

SECRET_KEY = "characterize-characterize-characterize"
SQLALCHEMY_DATABASE_URI = "sqlite:////app/superset_home/superset.db?timeout=30"
TALISMAN_ENABLED = False
RATELIMIT_ENABLED = False

SWITCH = pathlib.Path("/harness/mutator/mode")
SEEN = pathlib.Path("/harness/mutator/seen.jsonl")


def keys(value):
    return sorted(value) if isinstance(value, dict) else None


def seen(source):
    """Write down what the mutator could read when it was called."""
    body = request.get_json(silent=True) if has_request_context() and request.is_json else None
    held = g.get("form_data")
    form_data = (body or held or {}).get("form_data") or {}
    line = {
        "case": SWITCH.read_text().split()[0],
        "source": getattr(source, "name", None),
        "request": has_request_context(),
        "requestKeys": keys(body),
        "gFormDataKeys": keys(held),
        "dashboardId": form_data.get("dashboardId"),
        "sliceId": form_data.get("slice_id"),
    }
    with SEEN.open("a") as out:
        out.write(json.dumps(line) + "\n")


def DB_CONNECTION_MUTATOR(uri, params, username, security_manager, source):
    """The file's second word chooses: tag, raise, or raise inside the
    snippet's own guard."""
    seen(source)
    mode = SWITCH.read_text().split()[1]
    if mode == "raise":
        raise RuntimeError("the mutator raised")
    if mode == "raise-inside":
        with mock.patch.object(dashboard_tags, "dashboard_id", side_effect=RuntimeError("the body raised")):
            return dashboard_tags.tag_dashboard(uri, params, username, security_manager, source)
    return dashboard_tags.tag_dashboard(uri, params, username, security_manager, source)


if os.environ.get("SUPERSET_ASYNC"):
    FEATURE_FLAGS = {"GLOBAL_ASYNC_QUERIES": True}
    GLOBAL_ASYNC_QUERIES_JWT_SECRET = SECRET_KEY
    GLOBAL_ASYNC_QUERIES_CACHE_BACKEND = {
        "CACHE_TYPE": "RedisCache",
        "CACHE_REDIS_HOST": "redis",
        "CACHE_REDIS_PORT": 6379,
        "CACHE_REDIS_DB": 0,
        "CACHE_DEFAULT_TIMEOUT": 300,
    }
    CACHE_CONFIG = {
        "CACHE_TYPE": "RedisCache",
        "CACHE_DEFAULT_TIMEOUT": 300,
        "CACHE_KEY_PREFIX": "superset_",
        "CACHE_REDIS_URL": "redis://redis:6379/1",
    }
    DATA_CACHE_CONFIG = {**CACHE_CONFIG, "CACHE_KEY_PREFIX": "superset_data_"}

    class CeleryConfig:
        broker_url = "redis://redis:6379/2"
        result_backend = "redis://redis:6379/3"
        imports = ("superset.sql_lab", "superset.tasks.async_queries")

    CELERY_CONFIG = CeleryConfig
