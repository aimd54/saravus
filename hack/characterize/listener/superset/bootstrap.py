# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
"""The Trino database, one dataset on lake.sales.daily, a dashboard with
two charts, and one chart outside it."""

import json

from superset.app import create_app

app = create_app()
with app.app_context():
    from superset import db, security_manager
    from superset.connectors.sqla.models import SqlaTable, SqlMetric, TableColumn
    from superset.models.core import Database
    from superset.models.dashboard import Dashboard
    from superset.models.slice import Slice

    admin = security_manager.find_user("ada")
    lake = Database(database_name="lake", expose_in_sqllab=True)
    lake.set_sqlalchemy_uri("trino://superset:characterize@trino:8443/lake/sales")
    lake.extra = json.dumps({"engine_params": {"connect_args": {"http_scheme": "https", "verify": "/harness/ca.pem"}}})
    db.session.add(lake)
    db.session.flush()

    daily = SqlaTable(table_name="daily", schema="sales", catalog="lake", database=lake, owners=[admin])
    daily.columns = [TableColumn(column_name="order_day", type="DATE", is_dttm=False), TableColumn(column_name="amount", type="BIGINT")]
    daily.metrics = [SqlMetric(metric_name="revenue", expression="sum(amount)")]
    db.session.add(daily)
    db.session.flush()

    def chart(name, viz_type, params):
        params = {"datasource": f"{daily.id}__table", "viz_type": viz_type, "adhoc_filters": [], **params}
        made = Slice(
            slice_name=name,
            viz_type=viz_type,
            datasource_type="table",
            datasource_id=daily.id,
            params=json.dumps(params),
            owners=[admin],
        )
        db.session.add(made)
        db.session.flush()
        return made

    table = {"query_mode": "aggregate", "groupby": ["order_day"], "metrics": ["revenue"], "row_limit": 100}
    total = chart("Revenue", "big_number_total", {"metric": "revenue"})
    by_day = chart("Revenue by day", "table", table)
    alone = chart("Revenue, alone", "table", {**table, "row_limit": 50})

    layout = {
        "DASHBOARD_VERSION_KEY": "v2",
        "ROOT_ID": {"type": "ROOT", "id": "ROOT_ID", "children": ["GRID_ID"]},
        "GRID_ID": {"type": "GRID", "id": "GRID_ID", "children": ["ROW-1"], "parents": ["ROOT_ID"]},
        "ROW-1": {
            "type": "ROW",
            "id": "ROW-1",
            "children": ["CHART-1", "CHART-2"],
            "parents": ["ROOT_ID", "GRID_ID"],
            "meta": {"background": "BACKGROUND_TRANSPARENT"},
        },
    }
    for n, made in ((1, total), (2, by_day)):
        layout[f"CHART-{n}"] = {
            "type": "CHART",
            "id": f"CHART-{n}",
            "children": [],
            "parents": ["ROOT_ID", "GRID_ID", "ROW-1"],
            "meta": {"chartId": made.id, "sliceName": made.slice_name, "uuid": str(made.uuid), "width": 6, "height": 50},
        }
    dashboard = Dashboard(
        dashboard_title="Daily revenue",
        slices=[total, by_day],
        owners=[admin],
        published=True,
        position_json=json.dumps(layout),
        json_metadata="{}",
    )
    db.session.add(dashboard)
    db.session.commit()
    print(json.dumps({"dashboard": dashboard.id, "database": lake.id, "charts": [total.id, by_day.id], "alone": alone.id}))
