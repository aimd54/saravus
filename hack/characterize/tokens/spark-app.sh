# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# Settings and functions to run Spark applications; sourced by the scripts
# that do.
submit=(
  --name token-actions
  --conf spark.extraListeners=io.openlineage.spark.agent.OpenLineageSparkListener
  --conf spark.openlineage.namespace=team-sales
  --conf spark.openlineage.transport.type=http
  --conf spark.openlineage.transport.url=http://localhost:5000
  --conf spark.openlineage.transport.auth.type=io.github.aimd54.saravus.openlineage.FileTokenProvider
  --conf spark.openlineage.transport.auth.tokenFile=/secret/token
)
# shellcheck disable=SC2034
OL_JAR=/harness/jars/openlineage-spark_2.13-1.55.0.jar
# shellcheck disable=SC2034
PROVIDER_JAR=/harness/saravus-openlineage.jar

# spark_app NAME ENDPOINT ARG...: start an application in the background.
spark_app() {
  local name="$1" endpoint="$2"
  shift 2
  dc run -d --name "saravus-char-token-$name" spark "${submit[@]}" \
    --conf "spark.openlineage.transport.endpoint=/$endpoint/api/v1/lineage" "$@" > "$OUT/up-$name.log" 2>&1 ||
    die "starting $name (see $OUT/up-$name.log)"
}
app_logged() { docker logs "saravus-char-token-$1" > "$OUT/$1.log" 2>&1 && grep -qF "$2" "$OUT/$1.log"; }
app_ended() { [[ "$(docker inspect -f '{{.State.Status}}' "saravus-char-token-$1")" == exited ]]; }
app_exit() { docker inspect -f '{{.State.ExitCode}}' "saravus-char-token-$1"; }
step() {
  : > "$OUT/control/spark-$1"
  wait_for "Spark's action $1 is done" 120 test -e "$OUT/control/spark-$1.done"
}

# spark_both NAME SARAVUS OTHER STEP...: start an application that sends to
# both addresses, with a token to the first.
spark_both() {
  local name="$1" saravus="$2" other="$3"
  shift 3
  dc run -d --name "saravus-char-token-$name" spark --name token-actions --jars "$OL_JAR,$PROVIDER_JAR" \
    --conf spark.extraListeners=io.openlineage.spark.agent.OpenLineageSparkListener \
    --conf spark.openlineage.namespace=team-sales \
    --conf spark.openlineage.transport.type=composite \
    --conf spark.openlineage.transport.transports.saravus.type=http \
    --conf "spark.openlineage.transport.transports.saravus.url=$saravus" \
    --conf spark.openlineage.transport.transports.saravus.endpoint=/api/v1/lineage \
    --conf spark.openlineage.transport.transports.saravus.auth.type=io.github.aimd54.saravus.openlineage.FileTokenProvider \
    --conf spark.openlineage.transport.transports.saravus.auth.tokenFile=/secret/token \
    --conf spark.openlineage.transport.transports.other.type=http \
    --conf "spark.openlineage.transport.transports.other.url=$other" \
    --conf spark.openlineage.transport.transports.other.endpoint=/api/v1/lineage \
    /harness/spark/actions.py "$@" > "$OUT/up-$name.log" 2>&1 || die "starting $name (see $OUT/up-$name.log)"
}
