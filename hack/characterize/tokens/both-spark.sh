# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# One application runs an action per case. It stops right after the last
# one, while the other server hangs.
# shellcheck source=spark-app.sh
. "$TOKENS/spark-app.sh"
spark_both spark-both http://127.0.0.1:5003 http://127.0.0.1:5004 warm-up "${CASES[@]/#/both-}" stop
step warm-up
settle none 12
for case in "${CASES[@]}"; do
  name="spark/$case"
  fault "$name" "$case"
  step "both-$case"
  printf '%s the action took %s s\n' "$name" "$(cat "$OUT/control/spark-both-$case.done")" >> "$OUTAGE/timings.txt"
  settle "$name" 12
done
fault spark/stop-other-hang other-hang
step stop
wait_for "the application ends" 120 app_ended spark-both
[[ "$(app_exit spark-both)" == 0 ]] || die "the application failed"
printf '%s stopping took %s s\n' spark/stop-other-hang "$(cat "$OUT/control/spark-stop.done")" >> "$OUTAGE/timings.txt"
settle spark/stop-other-hang 12
app_logged spark-both "" || die "reading the application's log"
