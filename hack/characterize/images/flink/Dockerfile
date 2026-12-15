# Copyright The saravus Authors
# SPDX-License-Identifier: Apache-2.0
#
# Flink with the pinned OpenLineage listener, Iceberg runtime and AWS
# bundle, Kafka connector and Hadoop client on its classpath.
ARG FLINK_IMAGE
FROM ${FLINK_IMAGE}
COPY --from=jars . /opt/flink/lib/
