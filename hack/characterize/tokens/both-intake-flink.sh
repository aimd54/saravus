# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
# shellcheck source=flink-app.sh
. "$TOKENS/flink-app.sh"
signed team-ingest 3000
dc up -d jobmanager taskmanager > "$OUT/up-flink-both-intake.log" 2>&1 || die "starting Flink (see $OUT/up-flink-both-intake.log)"
wait_for "Flink answers" 180 flink list
flink_case() {
  submit "$1"
  # shellcheck disable=SC2154 # submit sets job
  wait_for "the job $1 runs" 60 job_is "$job" RUNNING
  cancel "$job"
  wait_for "the job $1 is cancelled" 60 job_is "$job" CANCELED
}
picks() { echo "e['job']['name'] == '$1'"; }
export TYPES="ABORT START"
three_times flink_case
logged jobmanager "" || die "reading the JobManager's log"
dc rm -sf jobmanager taskmanager >/dev/null 2>&1 || die "stopping Flink"
