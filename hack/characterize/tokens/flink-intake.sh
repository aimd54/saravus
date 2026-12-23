# Copyright The saravus Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=bash
#
# Three jobs on one cluster, with detached job tracking on and checkpoint
# tracking off. One is cancelled and one submitted while the token is
# expired; the others end after it was renewed.
export FLINK_LINEAGE_URL=http://localhost:5001 FLINK_LINEAGE_ENDPOINT=/api/v1/lineage FLINK_NO_CHECKPOINT_EVENTS=true
dc up -d jobmanager taskmanager > "$OUT/up-flink-intake.log" 2>&1 || die "starting Flink (see $OUT/up-flink-intake.log)"
wait_for "Flink answers" 180 flink list
started="$(jobmanager_started)"

# submit NAME: start tokens.sql's job under NAME, and set job to its ID.
submit() {
  dc exec -T jobmanager bash -c "sed 's/token-stream/$1/' /harness/flink/tokens.sql > /tmp/$1.sql && ./bin/sql-client.sh -f /tmp/$1.sql" \
    > "$OUT/flink-$1.log" 2>&1 || die "submitting $1 (see $OUT/flink-$1.log)"
  job="$(job_of "$OUT/flink-$1.log")" || die "$1 did not start (see $OUT/flink-$1.log)"
}
cancel() { flink cancel "$1" > "$OUT/flink-cancel.log" 2>&1 || die "cancelling $1"; }

signed team-ingest 60
submit kept
kept="$job"
submit lost
lost="$job"
wait_for "the store holds both jobs' START" 60 stored START kept
wait_for "the store holds both jobs' START" 60 stored START lost
let_expire
before="$(refusals)"
submit late
late="$job"
wait_for "intake refuses the third job's START" 60 more_refusals "$before"
wait_for "the third job runs" 60 job_is "$late" RUNNING
before="$(refusals)"
cancel "$lost"
wait_for "the second job is cancelled" 60 job_is "$lost" CANCELED
wait_for "intake refuses the second job's end" 60 more_refusals "$before"
wait_for "the JobManager logs the refusal" 60 logged jobmanager "code: 401"
signed team-ingest 300
renewed="$(date +%s)"
cancel "$kept"
cancel "$late"
wait_for "the store holds the first job's end" 60 stored ABORT kept "$renewed"
wait_for "the store holds the third job's end" 60 stored ABORT late "$renewed"
ended abort kept || die "the first job's run did not end"
ended abort late || die "the third job's run did not end"
ended "" lost || die "the second job's run ended"
! stored START late || die "the store holds the START sent with the expired token"
(($(count_stored RUNNING %) == 0)) || die "events came from checkpoints"
[[ "$(jobmanager_started)" == "$started" ]] || die "the JobManager restarted"
keep_store flink
unset FLINK_LINEAGE_URL FLINK_LINEAGE_ENDPOINT FLINK_NO_CHECKPOINT_EVENTS
dc rm -sf jobmanager taskmanager >/dev/null 2>&1 || die "stopping Flink"
