# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# Functions that note in $OUTAGE/timings.txt how long a failure holds an
# engine; sourced by the scripts that make one.
now() { date +%s%3N; }
# timed NAME WHAT START: note the seconds since START, from now.
timed() {
  local ms=$(($(now) - $3))
  printf '%s %s took %d.%d s\n' "$1" "$2" $((ms / 1000)) $((ms % 1000 / 100)) >> "$OUTAGE/timings.txt"
}
# held RUN NAME: note how long sending held the task before its work and
# after it: from the client's creation to the end of that part of the log.
held() {
  task_logs "$1"
  python3 -I - "$OUT/airflow-task-$1.log" "$2" >> "$OUTAGE/timings.txt" <<'PY' || die "timing the task of $1"
import datetime, json, sys
file, name = sys.argv[1:]
seconds, since = [], None
for line in open(file):
    entry = json.loads(line)
    at = datetime.datetime.fromisoformat(entry["timestamp"])
    if entry["event"].startswith("OpenLineageClient will use"):
        since = at
    elif entry["event"] == "::endgroup::" and since:
        seconds.append((at - since).total_seconds())
        since = None
before, after = seconds
print(f"{name}/start the task's work waited {before:.1f} s")
print(f"{name}/end the task stayed {after:.1f} s after its work")
PY
}
