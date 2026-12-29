# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# One application runs an action per fault. It stops right after the last
# one, while the events of that action are still queued.
# shellcheck source=spark-app.sh
. "$TOKENS/spark-app.sh"
steps=()
for spec in "${FAULTS[@]}"; do steps+=("outage-${spec/ /-}"); done
spark_app spark-outage none --conf spark.openlineage.transport.url=http://127.0.0.1:5003 \
  --conf spark.openlineage.transport.endpoint=/api/v1/lineage --jars "$OL_JAR,$PROVIDER_JAR" \
  /harness/spark/actions.py warm-up "${steps[@]}" stop
step warm-up
settle none 12
for spec in "${FAULTS[@]}"; do
  read -r kind seconds <<< "$spec"
  name="spark/$kind-$seconds"
  fault "$name" "$kind" "$seconds"
  step "outage-$kind-$seconds"
  printf '%s the action took %s s\n' "$name" "$(cat "$OUT/control/spark-outage-$kind-$seconds.done")" >> "$OUTAGE/timings.txt"
  settle "$name" 12 "$seconds"
done
fault spark/stop-503-18 503 18
step stop
wait_for "the application ends" 120 app_ended spark-outage
[[ "$(app_exit spark-outage)" == 0 ]] || die "the application failed"
printf '%s stopping took %s s\n' spark/stop-503-18 "$(cat "$OUT/control/spark-stop.done")" >> "$OUTAGE/timings.txt"
settle spark/stop-503-18 12 18
app_logged spark-outage "" || die "reading the application's log"
