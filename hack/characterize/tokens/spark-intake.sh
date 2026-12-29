# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# One Spark application runs an action with a valid token, one after it
# has expired, and one after it was renewed.
command rm -f "$OUT"/control/spark-*
signed team-sales 60
spark_app spark-intake none --conf spark.openlineage.transport.url=http://localhost:5001 \
  --conf spark.openlineage.transport.endpoint=/api/v1/lineage --jars "$OL_JAR,$PROVIDER_JAR" \
  /harness/spark/actions.py valid expired renewed
step valid
wait_for "the store holds the first action's events" 60 stored COMPLETE '%.tokens_valid'
let_expire
before="$(refusals)"
step expired
wait_for "intake refuses the second action's events" 60 more_refusals "$before"
wait_for "Spark logs the refusal" 60 app_logged spark-intake "code: 401"
signed team-sales 300
renewed="$(date +%s)"
step renewed
wait_for "the store holds the third action's events" 60 stored COMPLETE '%.tokens_renewed' "$renewed"
wait_for "the application ends" 60 app_ended spark-intake
[[ "$(app_exit spark-intake)" == 0 ]] || die "the application failed (see $OUT/spark-intake.log)"
wait_for "the store holds the application's end" 60 stored COMPLETE token_actions "$renewed"
app_logged spark-intake "" || die "reading the application's log"
for kind in START RUNNING COMPLETE; do
  ! stored "$kind" '%.tokens_expired' || die "the store holds an event sent with the expired token"
done
keep_store spark
