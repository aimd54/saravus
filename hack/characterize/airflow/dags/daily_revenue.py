# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
"""The daily revenue job: one Spark submission per day, scheduled from
CHAR_START with catch-up, so the first run records scheduled runs. The day
comes from run_after, since a run triggered by hand has no logical date."""

import os
from datetime import datetime, timezone

from airflow.providers.apache.spark.operators.spark_submit import SparkSubmitOperator
from airflow.sdk import DAG

start = datetime.fromisoformat(os.environ["CHAR_START"]).replace(tzinfo=timezone.utc)

with DAG(
    dag_id="daily_revenue",
    schedule="@daily",
    start_date=start,
    catchup=True,
    max_active_runs=1,
    is_paused_upon_creation=False,
    params={"fail": False},
):
    SparkSubmitOperator(
        task_id="compute_revenue",
        conn_id="spark_local",
        application="/harness/spark/daily_revenue.py",
        application_args=["{{ dag_run.run_after | ds }}", "{{ 'fail' if params.fail else 'ok' }}"],
        name="daily-revenue",
        retries=0,
    )
