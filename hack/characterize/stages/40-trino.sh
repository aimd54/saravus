# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# Trino reads gold.revenue, writes gold.revenue_by_day from it, and runs
# one insert that fails on a division by zero. The listener's default
# query types leave reads out, so only the two writes are waited for.
dc up -d trino > "$RUN/up-trino.log" 2>&1 || die "starting Trino (see $RUN/up-trino.log)"
# The client's user agent, which the events carry, names the kernel's
# release unless os.version is set.
sql() { dc exec -T -e JAVA_TOOL_OPTIONS=-Dos.version=linux trino trino --user characterize --execute "$1"; }
wait_for "Trino answers" 300 sql "SELECT 1"

sql "SELECT order_day, revenue FROM lake.gold.revenue ORDER BY order_day" > "$RUN/trino-read.log" 2>&1 ||
  die "reading gold.revenue (see $RUN/trino-read.log)"
rows="$(grep -cE '^"[0-9]{4}-[0-9]{2}-[0-9]{2}","[0-9]+"$' "$RUN/trino-read.log" || true)"
((rows >= 4)) || die "Trino read $rows rows of gold.revenue, not 4 (see $RUN/trino-read.log)"

ctas="CREATE TABLE lake.gold.revenue_by_day AS SELECT order_day, sum(revenue) AS revenue FROM lake.gold.revenue GROUP BY order_day"
failing="INSERT INTO lake.gold.revenue_by_day SELECT order_day, 1 / (revenue - revenue) FROM lake.gold.revenue"
sql "$ctas" > "$RUN/trino-ctas.log" 2>&1 || die "writing gold.revenue_by_day (see $RUN/trino-ctas.log)"
if sql "$failing" > "$RUN/trino-failing.log" 2>&1; then
  die "the failing query succeeded"
fi
grep -qi 'division by zero' "$RUN/trino-failing.log" || die "the failing query failed for another reason (see $RUN/trino-failing.log)"

# query_recorded SQL TYPE: whether the run of SQL has both a START and a
# TYPE event. Trino names a job after its query ID, so the job is found by
# its SQL.
query_recorded() {
  local job
  job="$(python3 -I - "$RUN/recordings" "$1" <<'PY'
import json, pathlib, sys
recordings, sql = sys.argv[1:]
for body in sorted(pathlib.Path(recordings).glob("*-trino.json")):
    job = json.loads(body.read_bytes())["job"]
    if job["facets"]["sql"]["query"] == sql:
        print(job["name"])
        sys.exit()
sys.exit(1)
PY
  )" || return 1
  run_recorded trino "$job" "$2"
}
wait_for "gold.revenue_by_day holds 3 rows" 60 at_least_rows gold revenue_by_day 3
wait_for "the write to gold.revenue_by_day is recorded from START to COMPLETE" 60 query_recorded "$ctas" COMPLETE
wait_for "the failing insert is recorded from START to FAIL" 60 query_recorded "$failing" FAIL
