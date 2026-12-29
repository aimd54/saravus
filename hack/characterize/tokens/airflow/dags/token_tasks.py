# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
"""One task that waits until the driver creates /control/airflow-STEP, so
that the token can change between a run's START and COMPLETE events."""

import time
from pathlib import Path

from airflow.sdk import dag, task


@dag(dag_id="token_tasks", schedule=None, params={"step": ""}, is_paused_upon_creation=False)
def token_tasks():
    @task
    def wait(params=None):
        go = Path(f"/control/airflow-{params['step']}")
        while not go.exists():
            time.sleep(0.5)

    wait()


token_tasks()
