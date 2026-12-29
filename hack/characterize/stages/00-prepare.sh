# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# A clean recording directory, the pinned jars, Polaris's image and the
# harness's own images.
dc down -v --remove-orphans >/dev/null 2>&1 || true
command rm -rf "$RUN/recordings" "$RUN/out"
mkdir -p "$RUN/recordings" "$RUN/out"

fetch flink "$OPENLINEAGE_FLINK_JAR" "$OPENLINEAGE_FLINK_SHA256"
fetch flink "$ICEBERG_FLINK_JAR" "$ICEBERG_FLINK_SHA256"
fetch flink "$ICEBERG_AWS_JAR" "$ICEBERG_AWS_SHA256"
fetch flink "$FLINK_KAFKA_JAR" "$FLINK_KAFKA_SHA256"
fetch flink "$HADOOP_API_JAR" "$HADOOP_API_SHA256"
fetch flink "$HADOOP_RUNTIME_JAR" "$HADOOP_RUNTIME_SHA256"
fetch spark "$OPENLINEAGE_SPARK_JAR" "$OPENLINEAGE_SPARK_SHA256"
fetch spark "$ICEBERG_SPARK_JAR" "$ICEBERG_SPARK_SHA256"
fetch spark "$ICEBERG_AWS_JAR" "$ICEBERG_AWS_SHA256"

"$HERE/images/polaris.sh" "$RUN" || die "Polaris's image (see $RUN/polaris-build.log)"
dc build > "$RUN/build.log" 2>&1 || die "the harness's images (see $RUN/build.log)"
