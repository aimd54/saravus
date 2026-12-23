# Copyright The saravus Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=bash
#
# Records how a cancelled, a failed and a finished Flink job end, with
# detached job tracking on and checkpoint tracking off, and replaces
# internal/fixtures/ends. A step that does not reach its state fails the
# run, which then writes nothing there.
command rm -rf "$RUN/recordings"
mkdir -p "$RUN/recordings"
export FLINK_LINEAGE_URL=http://localhost:5002 FLINK_LINEAGE_ENDPOINT=/flink/api/v1/lineage FLINK_NO_CHECKPOINT_EVENTS=true
flink() { dc exec -T jobmanager ./bin/flink "$@"; }
job_is() { flink list -a 2>/dev/null | grep "$1" | grep -F "($2)" >/dev/null; }

token ends-token
dc up -d recorder jobmanager taskmanager > "$OUT/up-ends.log" 2>&1 || die "starting Flink (see $OUT/up-ends.log)"
wait_for "Flink answers" 180 flink list
dc exec -T jobmanager ./bin/sql-client.sh -f /harness/flink/ends.sql > "$OUT/ends-sql.log" 2>&1 ||
  die "submitting the jobs (see $OUT/ends-sql.log)"
wait_for "stream-failed has failed" 60 job_is stream-failed FAILED
wait_for "stream-finished has finished" 60 job_is stream-finished FINISHED
job_is stream-cancelled RUNNING || die "stream-cancelled does not run"
cancelled="$(flink list -r 2>/dev/null | grep stream-cancelled | grep -oE '[0-9a-f]{32}')" || die "stream-cancelled has no ID"
# Its checkpoints would have sent RUNNING events by now.
checkpoints() {
  dc exec -T capture python3 -I -c 'import json, sys, urllib.request
print(json.load(urllib.request.urlopen(f"http://127.0.0.1:8081/jobs/{sys.argv[1]}/checkpoints"))["counts"]["completed"])' "$cancelled"
}
completed="$(checkpoints)"
((completed >= 3)) || die "only $completed checkpoints completed"
log "stream-cancelled completed $completed checkpoints"
flink cancel "$cancelled" > "$OUT/ends-cancel.log" 2>&1 || die "cancelling stream-cancelled"
wait_for "stream-cancelled is cancelled" 60 job_is stream-cancelled CANCELED
wait_for "stream-cancelled is recorded from START to ABORT" 60 run_recorded flink stream-cancelled ABORT
wait_for "stream-failed is recorded from START to FAIL" 60 run_recorded flink stream-failed FAIL
wait_for "stream-finished is recorded from START to COMPLETE" 60 run_recorded flink stream-finished COMPLETE
sleep 5
(($(recorded flink) * 2 == $(find "$RUN/recordings" -name '*-flink*.json' | wc -l))) || die "an event has no description"

ends="$OUT/ends"
mkdir -p "$ends/http"
command cp -f "$RUN/recordings/"* "$ends/http/"
needles=(-needle "$HOME" -needle "$ROOT" -needle "$(uname -n)" -needle "$(uname -r)")
user="$(id -un)"
((${#user} < 3)) || needles+=(-needle "$user")
grep -E '^(FLINK_IMAGE|OPENLINEAGE_FLINK_JAR|OPENLINEAGE_FLINK_SHA256)=' "$HERE/pins.env" > "$OUT/ends.env"
platform="$(uname -s | tr '[:upper:]' '[:lower:]')/$(uname -m), Docker $(docker version --format '{{.Server.Version}}')"
manifest() { (cd "$ROOT" && go run ./hack/characterize/manifest "$@"); }
manifest write -dir "$ends" -events=false -pins "$OUT/ends.env" -platform "$platform" -date "$(date -u +%F)" || die "writing the manifest"
manifest scrub -dir "$ends" "${needles[@]}" || die "the recording holds values from this workstation"
dest="$ROOT/internal/fixtures/ends"
command rm -rf "$dest/http" "$dest/manifest.json"
mkdir -p "$dest"
command cp -rf "$ends/http" "$ends/manifest.json" "$dest/"
log "installed $(recorded flink) recorded bodies"
unset FLINK_LINEAGE_URL FLINK_LINEAGE_ENDPOINT FLINK_NO_CHECKPOINT_EVENTS
dc rm -sf recorder jobmanager taskmanager >/dev/null 2>&1 || die "stopping Flink"
