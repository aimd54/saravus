# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# One Spark application runs an action per state of the file; then two
# submissions differ only in which classloader holds each jar.
# shellcheck source=spark-app.sh
. "$TOKENS/spark-app.sh"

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
