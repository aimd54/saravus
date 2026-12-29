# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Airflow with its OpenLineage and Trino providers pinned.
ARG AIRFLOW_IMAGE
FROM ${AIRFLOW_IMAGE}
ARG AIRFLOW_VERSION
ARG AIRFLOW_OPENLINEAGE_PROVIDER
ARG AIRFLOW_TRINO_PROVIDER
ARG AIRFLOW_TRINO_CLIENT
RUN pip install --no-cache-dir \
      "apache-airflow==${AIRFLOW_VERSION}" \
      "apache-airflow-providers-openlineage==${AIRFLOW_OPENLINEAGE_PROVIDER}" \
      "apache-airflow-providers-trino==${AIRFLOW_TRINO_PROVIDER}" \
      "trino==${AIRFLOW_TRINO_CLIENT}"
