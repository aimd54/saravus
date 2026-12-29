# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# Functions to run Flink jobs; sourced by the scripts that do.
flink() { dc exec -T jobmanager ./bin/flink "$@"; }
job_is() { flink list -a 2>/dev/null | grep "$1" | grep -F "($2)" >/dev/null; }
jobmanager_started() { docker inspect -f '{{.State.StartedAt}} {{.RestartCount}}' "$(dc ps -q jobmanager)"; }
# job_of LOG: print the ID of the job that the SQL client started.
job_of() { grep -oE 'Job ID: [0-9a-f]{32}' "$1" | grep -oE '[0-9a-f]{32}'; }

# submit NAME: start tokens.sql's job under NAME, and set job to its ID.
submit() {
  dc exec -T jobmanager bash -c "sed 's/token-stream/$1/' /harness/flink/tokens.sql > /tmp/$1.sql && ./bin/sql-client.sh -f /tmp/$1.sql" \
    > "$OUT/flink-$1.log" 2>&1 || die "submitting $1 (see $OUT/flink-$1.log)"
  # shellcheck disable=SC2034
  job="$(job_of "$OUT/flink-$1.log")" || die "$1 did not start (see $OUT/flink-$1.log)"
}
cancel() { flink cancel "$1" > "$OUT/flink-cancel.log" 2>&1 || die "cancelling $1"; }
