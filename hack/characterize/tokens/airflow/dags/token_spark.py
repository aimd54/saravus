# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
"""Two Spark jobs, one after the other. Airflow adds its own transport
settings to the first, which has none; the second has the provider's."""

from airflow.providers.apache.spark.operators.spark_submit import SparkSubmitOperator
from airflow.sdk import DAG

listener = {
    "spark.jars": "/opt/harness/jars/openlineage-spark_2.13-1.55.0.jar,/harness/saravus-openlineage.jar",
    "spark.extraListeners": "io.openlineage.spark.agent.OpenLineageSparkListener",
    "spark.openlineage.namespace": "team-sales",
}
token = {
    "spark.openlineage.transport.type": "http",
    "spark.openlineage.transport.url": "http://localhost:5001",
    "spark.openlineage.transport.auth.type": "io.github.aimd54.saravus.openlineage.FileTokenProvider",
    "spark.openlineage.transport.auth.tokenFile": "/secret/token",
}


def submit(name: str, conf: dict[str, str]) -> SparkSubmitOperator:
    return SparkSubmitOperator(
        task_id=name,
        name=name,
        conn_id="spark_local",
        application="/harness/spark/actions.py",
        application_args=[name],
        conf={**conf, "spark.app.name": name},
        retries=0,
    )


with DAG(dag_id="token_spark", schedule=None, is_paused_upon_creation=False):
    submit("injected", listener) >> submit("own", listener | token)
