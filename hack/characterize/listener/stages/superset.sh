# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# A dashboard with two charts, a chart outside it and SQL Lab, each opened
# in a browser. The mutator is senders/superset/dashboard_tags.py, except
# where a case has it raise.
dc build superset worker browser > "$RUN/build-superset.log" 2>&1 || die "Superset's images (see $RUN/build-superset.log)"
superset_run() { dc run --rm --no-deps -T superset "$@"; }
superset_run python /snippet/check_dashboard_tags.py > "$RUN/check-tags.log" 2>&1 ||
  die "the snippet's own checks (see $RUN/check-tags.log)"
grep -q 'every check passed' "$RUN/check-tags.log" || die "the snippet's checks did not run"

mode() { printf '%s %s\n' "$1" "$2" > "$RUN/mutator/mode"; }
mode preparation tag
{
  superset_run superset db upgrade &&
    superset_run superset fab create-admin --username ada --firstname Ada --lastname L --email ada@example.com --password characterize &&
    superset_run superset init
} > "$RUN/superset-init.log" 2>&1 || die "preparing Superset (see $RUN/superset-init.log)"
superset_run python /app/pythonpath/bootstrap.py > "$RUN/superset-bootstrap.log" 2>&1 ||
  die "Superset's charts (see $RUN/superset-bootstrap.log)"
made="$(grep '^{"dashboard"' "$RUN/superset-bootstrap.log")" || die "Superset's charts are not made (see $RUN/superset-bootstrap.log)"
made_id() { json "$1" <<< "$made"; }
dashboard="$(made_id 'd["dashboard"]')"
alone="$(made_id 'd["alone"]')"
database="$(made_id 'd["database"]')"

healthy() { dc exec -T superset curl -fsS http://127.0.0.1:8088/health; }
# open CASE MODE PAGE ID: open a page in a browser, the mutator in MODE.
open() {
  drop_recordings
  mode "$1" "$2"
  dc run --rm --no-deps -T browser node /harness/superset.js "$3" "$4" > "$out/log/$1.json" 2> "$RUN/browser-$1.log" ||
    die "opening $3 for $1 (see $RUN/browser-$1.log)"
}
# answered CASE N: N answers of CASE hold rows and none holds an error.
answered() {
  json "sum(bool(a.get('rows')) for a in d) >= $2 and not any(a.get('errors') for a in d)" < "$out/log/$1.json" | grep -x True >/dev/null ||
    die "$1 did not get its rows (see $out/log/$1.json)"
}

dc up -d superset > "$RUN/up-superset.log" 2>&1 || die "starting Superset (see $RUN/up-superset.log)"
wait_for "Superset answers" 180 healthy
open superset-dashboard tag dashboard "$dashboard"
answered superset-dashboard 2
keep_case superset-dashboard 2
open superset-chart-alone tag chart "$alone"
answered superset-chart-alone 1
keep_case superset-chart-alone 1
open superset-sqllab tag sqllab "$database"
answered superset-sqllab 1
keep_case superset-sqllab 1

open superset-mutator-raises raise dashboard "$dashboard"
json "len(d) >= 2 and all(a.get('errors') for a in d)" < "$out/log/superset-mutator-raises.json" | grep -x True >/dev/null ||
  die "a raising mutator did not fail the charts (see $out/log/superset-mutator-raises.json)"
(($(recorded trino) == 0)) || die "a query reached Trino though the mutator raised"
open superset-mutator-guarded raise-inside dashboard "$dashboard"
answered superset-mutator-guarded 2
keep_case superset-mutator-guarded 2

SUPERSET_ASYNC=1
export SUPERSET_ASYNC
dc up -d redis superset worker > "$RUN/up-worker.log" 2>&1 || die "starting the worker (see $RUN/up-worker.log)"
wait_for "Superset answers again" 180 healthy
worker_ready() { dc logs --no-log-prefix worker 2>&1 | grep 'celery@worker ready' >/dev/null; }
wait_for "the worker is ready" 180 worker_ready
open superset-dashboard-worker tag dashboard "$dashboard"
answered superset-dashboard-worker 2
keep_case superset-dashboard-worker 2
dc logs --no-log-prefix worker > "$RUN/worker.log" 2>&1
grep -q 'load_chart_data_into_cache.*succeeded' "$RUN/worker.log" || die "the worker loaded no chart (see $RUN/worker.log)"
unset SUPERSET_ASYNC

command cp -f "$RUN/mutator/seen.jsonl" "$out/log/mutator.jsonl"
