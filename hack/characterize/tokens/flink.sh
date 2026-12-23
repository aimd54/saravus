# Copyright The saravus Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=bash
#
# One streaming job runs through every state of the file. The SQL client
# sends its START; the JobManager sends RUNNING events from checkpoints
# and the last event. Then a cluster is configured with a class that no
# jar holds.
flink() { dc exec -T jobmanager ./bin/flink "$@"; }
job_is() { flink list -a 2>/dev/null | grep "$1" | grep -F "($2)" >/dev/null; }
jobmanager_started() { docker inspect -f '{{.State.StartedAt}} {{.RestartCount}}' "$(dc ps -q jobmanager)"; }

token flink-token-1
dc up -d jobmanager taskmanager > "$OUT/up-flink.log" 2>&1 || die "starting Flink (see $OUT/up-flink.log)"
wait_for "Flink answers" 180 flink list
started="$(jobmanager_started)"
dc exec -T jobmanager ./bin/sql-client.sh -f /harness/flink/tokens.sql > "$OUT/flink-sql.log" 2>&1 ||
  die "submitting the job (see $OUT/flink-sql.log)"
# job_of LOG: print the ID of the job that the SQL client started.
job_of() { grep -oE 'Job ID: [0-9a-f]{32}' "$1" | grep -oE '[0-9a-f]{32}'; }
job="$(job_of "$OUT/flink-sql.log")" ||
  die "no job started (see $OUT/flink-sql.log)"
wait_for "the SQL client sends the first token" 60 sent flink flink-token-1 START token-stream
wait_for "the JobManager sends the first token" 60 sent flink flink-token-1 RUNNING token-stream
token flink-token-2
wait_for "the JobManager sends the second token" 60 sent flink flink-token-2 RUNNING token-stream
no_token
wait_for "the JobManager logs the missing file" 60 logged jobmanager "reading the token file /secret/token"
empty_token
wait_for "the JobManager logs the empty file" 60 logged jobmanager "the token file /secret/token is empty"
job_is "$job" RUNNING || die "the job no longer runs"
token flink-token-3
wait_for "the JobManager sends the restored token" 60 sent flink flink-token-3 RUNNING token-stream
flink cancel "$job" > "$OUT/flink-cancel.log" 2>&1 || die "cancelling the job"
wait_for "the JobManager sends the last event" 60 sent flink flink-token-3 ABORT token-stream
[[ "$(jobmanager_started)" == "$started" ]] || die "the JobManager restarted"
logged jobmanager "" || die "reading the JobManager's log"
only_tokens flink flink-token-1 flink-token-2 flink-token-3
dc rm -sf jobmanager taskmanager >/dev/null 2>&1 || die "stopping Flink"

before="$(count flink)"
export FLINK_PROVIDER_CLASS=io.github.aimd54.saravus.openlineage.Absent
dc up -d jobmanager taskmanager > "$OUT/up-flink-absent.log" 2>&1 || die "starting Flink (see $OUT/up-flink-absent.log)"
wait_for "Flink answers without the class" 180 flink list
dc exec -T jobmanager ./bin/sql-client.sh -f /harness/flink/tokens.sql > "$OUT/flink-absent-sql.log" 2>&1 ||
  die "running the SQL client (see $OUT/flink-absent-sql.log)"
dc exec -T jobmanager bash -c 'cat log/*sql-client*.log' > "$OUT/flink-absent-client.log" || die "reading the SQL client's log"
grep -qF "No class matches io.github.aimd54.saravus.openlineage.Absent" "$OUT/flink-absent-client.log" || die "the SQL client's log does not name the class"
grep -qF "Could not execute SQL statement" "$OUT/flink-absent-sql.log" || die "the job was submitted without the class"
flink list -a > "$OUT/flink-absent-jobs.log" 2>&1 || die "listing the jobs"
grep -qF "No running jobs" "$OUT/flink-absent-jobs.log" || die "a job runs without the class"
[[ "$(count flink)" == "$before" ]] || die "events arrived without the class"
log "without the class, Flink refuses the job"
unset FLINK_PROVIDER_CLASS
dc rm -sf jobmanager taskmanager >/dev/null 2>&1 || die "stopping Flink"
