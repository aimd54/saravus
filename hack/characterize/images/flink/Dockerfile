# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Flink with the pinned OpenLineage listener, Iceberg runtime and AWS
# bundle, Kafka connector and Hadoop client on its classpath.
ARG FLINK_IMAGE
FROM ${FLINK_IMAGE}
COPY --from=jars . /opt/flink/lib/
