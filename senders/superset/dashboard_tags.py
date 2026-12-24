# Copyright The saravus Authors
# SPDX-License-Identifier: Apache-2.0
"""Tags Superset's Trino queries with the dashboard they were made for.

In superset_config.py, with this file beside it:

    from dashboard_tags import tag_dashboard as DB_CONNECTION_MUTATOR

A query made for dashboard 12 then carries the client tag
"superset.dashboard=12". A query whose dashboard is not known, or a
failure here, leaves the connection as it was: Superset fails the
person's query when a mutator raises.

The ID comes from the browser's request, so a person can send another.
"""

import json
import logging
from contextlib import suppress

from flask import g, has_request_context, request

PREFIX = "superset.dashboard="


def chart_request():
    """The body of the chart's request. A Celery worker has no request, and
    finds the body where Superset's task puts it, in flask.g."""
    if has_request_context():
        if request.is_json:
            return request.get_json(silent=True)
        # An export posts the same body as a form field.
        return json.loads(request.form.get("form_data", "null"))
    return g.get("form_data")


def dashboard_id():
    """The dashboard's ID, or None outside a dashboard."""
    body = chart_request()
    form_data = body.get("form_data") if isinstance(body, dict) else None
    found = form_data.get("dashboardId") if isinstance(form_data, dict) else None
    if isinstance(found, bool) or not isinstance(found, (int, str)):
        return None
    return int(found) if int(found) > 0 else None


def tag_dashboard(uri, params, username, security_manager, source):
    try:
        if uri.get_backend_name() != "trino":
            return uri, params
        dashboard = dashboard_id()
        if dashboard is None:
            return uri, params
        connect = dict(params.get("connect_args") or {})
        connect["client_tags"] = [*(connect.get("client_tags") or []), f"{PREFIX}{dashboard}"]
        return uri, {**params, "connect_args": connect}
    except Exception as err:  # pylint: disable=broad-except
        # The error's message can quote the request, so its type is logged.
        with suppress(Exception):
            logging.getLogger(__name__).warning("a query goes out without its dashboard's tag: %s", type(err).__name__)
        return uri, params
