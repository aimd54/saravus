# Copyright The saravus Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=bash
#
# One Spark application runs an action per state of the file; then two
# submissions differ only in which classloader holds each jar.
submit=(
  --name token-actions
  --conf spark.extraListeners=io.openlineage.spark.agent.OpenLineageSparkListener
  --conf spark.openlineage.namespace=team-sales
  --conf spark.openlineage.transport.type=http
  --conf spark.openlineage.transport.url=http://localhost:5000
  --conf spark.openlineage.transport.auth.type=io.github.aimd54.saravus.openlineage.FileTokenProvider
  --conf spark.openlineage.transport.auth.tokenFile=/secret/token
)
OL_JAR=/harness/jars/openlineage-spark_2.13-1.55.0.jar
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

token spark-token-1
spark_app spark-app spark --jars "$OL_JAR,$PROVIDER_JAR" /harness/spark/actions.py one two missing empty restored
step one
wait_for "Spark sends the first token" 60 sent spark spark-token-1 COMPLETE '*execute_insert*'
token spark-token-2
step two
wait_for "Spark sends the second token" 60 sent spark spark-token-2 COMPLETE '*execute_insert*'
no_token
step missing
wait_for "Spark logs the missing file" 60 app_logged spark-app "reading the token file /secret/token"
empty_token
step empty
wait_for "Spark logs the empty file" 60 app_logged spark-app "the token file /secret/token is empty"
token spark-token-3
step restored
wait_for "Spark sends the restored token" 60 sent spark spark-token-3 COMPLETE '*execute_insert*'
wait_for "the application ends" 60 app_ended spark-app
app_logged spark-app "" || die "reading the application's log"
[[ "$(app_exit spark-app)" == 0 ]] || die "the application failed (see $OUT/spark-app.log)"
only_tokens spark spark-token-1 spark-token-2 spark-token-3

# Both jars on the driver's class path load; the provider does not when
# OpenLineage's jar is there and the provider comes with --jars.
: > "$OUT/control/spark-together"
spark_app spark-together spark-together --driver-class-path "$OL_JAR:$PROVIDER_JAR" /harness/spark/actions.py together
wait_for "the application with both jars on the class path ends" 120 app_ended spark-together
sent spark-together spark-token-3 COMPLETE '*execute_insert*' || die "it sent no event"
: > "$OUT/control/spark-apart"
spark_app spark-apart spark-apart --driver-class-path "$OL_JAR" --jars "$PROVIDER_JAR" /harness/spark/actions.py apart
wait_for "the application with the jars apart ends" 120 app_ended spark-apart
app_logged spark-apart "No class matches io.github.aimd54.saravus.openlineage.FileTokenProvider" || die "the provider's class was found"
log "with the jars apart: exit status $(app_exit spark-apart), $(count spark-apart) events, action done: $(test -e "$OUT/control/spark-apart.done" && echo yes || echo no)"
