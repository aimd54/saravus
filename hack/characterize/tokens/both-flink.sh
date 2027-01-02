# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# Per case, one job submitted during it, and cancelled during it again.
# shellcheck source=flink-app.sh
. "$TOKENS/flink-app.sh"
dc up -d jobmanager taskmanager > "$OUT/up-flink-both.log" 2>&1 || die "starting Flink (see $OUT/up-flink-both.log)"
wait_for "Flink answers" 180 flink list
for case in "${CASES[@]}"; do
  name="flink/$case"
  fault "$name/submit" "$case"
  start="$(now)"
  submit "both-$case"
  timed "$name/submit" "submitting" "$start"
  settle "$name/submit" 12
  fault "$name/cancel" "$case"
  start="$(now)"
  # shellcheck disable=SC2154 # submit sets job
  cancel "$job"
  until job_is "$job" CANCELED; do sleep 0.5; done
  timed "$name/cancel" "cancelling" "$start"
  settle "$name/cancel" 12
done
logged jobmanager "" || die "reading the JobManager's log"
dc rm -sf jobmanager taskmanager >/dev/null 2>&1 || die "stopping Flink"
