# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# Per fault, one job submitted during it, and cancelled during it again.
# shellcheck source=flink-app.sh
. "$TOKENS/flink-app.sh"
export FLINK_LINEAGE_URL=http://127.0.0.1:5003 FLINK_LINEAGE_ENDPOINT=/api/v1/lineage FLINK_NO_CHECKPOINT_EVENTS=true
dc up -d jobmanager taskmanager > "$OUT/up-flink-outage.log" 2>&1 || die "starting Flink (see $OUT/up-flink-outage.log)"
wait_for "Flink answers" 180 flink list
for spec in "${FAULTS[@]}"; do
  read -r kind seconds <<< "$spec"
  name="flink/$kind-$seconds"
  fault "$name/submit" "$kind" "$seconds"
  start="$(now)"
  submit "outage-$kind-$seconds"
  timed "$name/submit" "submitting" "$start"
  settle "$name/submit" 12 "$seconds"
  fault "$name/cancel" "$kind" "$seconds"
  start="$(now)"
  cancel "$job"
  until job_is "$job" CANCELED; do sleep 0.5; done
  timed "$name/cancel" "cancelling" "$start"
  settle "$name/cancel" 12 "$seconds"
done
logged jobmanager "" || die "reading the JobManager's log"
unset FLINK_LINEAGE_URL FLINK_LINEAGE_ENDPOINT FLINK_NO_CHECKPOINT_EVENTS
dc rm -sf jobmanager taskmanager >/dev/null 2>&1 || die "stopping Flink"
