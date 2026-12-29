# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Airflow with its OpenLineage and Spark providers pinned, and Spark and
# its Java copied from the pinned Spark image, so that the DAG's task
# submits the Spark job in local mode from this container.
ARG SPARK_IMAGE
ARG AIRFLOW_IMAGE
FROM ${SPARK_IMAGE} AS spark

FROM ${AIRFLOW_IMAGE}
ARG AIRFLOW_VERSION
ARG AIRFLOW_OPENLINEAGE_PROVIDER
ARG AIRFLOW_SPARK_PROVIDER
USER root
COPY --from=spark /opt/java/openjdk /opt/java/openjdk
COPY --from=spark /opt/spark /opt/spark
COPY --from=jars . /opt/harness/jars/
ENV JAVA_HOME=/opt/java/openjdk SPARK_HOME=/opt/spark PYSPARK_PYTHON=python3
ENV PATH=/opt/spark/bin:/opt/java/openjdk/bin:$PATH
USER airflow
RUN pip install --no-cache-dir \
      "apache-airflow==${AIRFLOW_VERSION}" \
      "apache-airflow-providers-openlineage==${AIRFLOW_OPENLINEAGE_PROVIDER}" \
      "apache-airflow-providers-apache-spark==${AIRFLOW_SPARK_PROVIDER}"
