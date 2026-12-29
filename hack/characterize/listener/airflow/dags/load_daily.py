# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
"""One write to Trino. The first try divides by zero and the second
succeeds."""

from datetime import timedelta

from airflow.providers.common.sql.operators.sql import SQLExecuteQueryOperator
from airflow.sdk import DAG

with DAG(dag_id="load_daily", schedule=None, is_paused_upon_creation=False):
    SQLExecuteQueryOperator(
        task_id="insert_daily",
        conn_id="trino",
        sql="INSERT INTO lake.sales.daily "
        "SELECT order_day, sum(amount) / (count(*) * ({{ ti.try_number }} - 1)) "
        "FROM lake.sales.orders GROUP BY order_day",
        retries=1,
        retry_delay=timedelta(seconds=1),
    )
