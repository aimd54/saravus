# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# Airflow runs daily_revenue on schedule from two days ago, then once by
# hand, then once by hand with {"fail": true}; each run submits the Spark
# job that appends to gold.revenue.
CHAR_START="${CHAR_DAYS[1]}"
export CHAR_START
dc up -d airflow > "$RUN/up-airflow.log" 2>&1 || die "starting Airflow (see $RUN/up-airflow.log)"
af() { dc exec -T airflow airflow "$@"; }
dag_listed() { af dags list -o plain | grep daily_revenue >/dev/null; }
wait_for "Airflow lists daily_revenue" 300 dag_listed

# runs STATE PREFIX: how many runs whose ID starts with PREFIX are in STATE.
runs() {
  af dags list-runs daily_revenue -o json 2>/dev/null |
    json "sum(1 for r in d if r['state'] == '$1' and r['run_id'].startswith('$2'))"
}
at_least_runs() { (($(runs "$1" "$2") >= $3)); }
none_running() { (($(runs running "") == 0 && $(runs queued "") == 0)); }

wait_for "three scheduled runs have succeeded" 300 at_least_runs success scheduled__ 3
wait_for "no run is in progress" 600 none_running
(($(runs failed scheduled__) == 0)) || die "a scheduled run failed (see the task logs in the airflow container)"

af dags trigger daily_revenue > "$RUN/airflow-trigger.log" 2>&1 || die "triggering a manual run"
wait_for "the manual run has succeeded" 600 at_least_runs success manual__ 1
af dags trigger daily_revenue -c '{"fail": true}' >> "$RUN/airflow-trigger.log" 2>&1 || die "triggering the failing run"
wait_for "the failing run has failed" 600 at_least_runs failed manual__ 1

append=daily_revenue.append_data.lake_gold_revenue
wait_for "gold.revenue holds 4 rows" 60 at_least_rows gold revenue 4
for end in COMPLETE FAIL; do
  wait_for "a daily_revenue run is recorded by Airflow from START to $end" 60 run_recorded airflow daily_revenue "$end"
  wait_for "an append to gold.revenue is recorded by Spark from START to $end" 60 run_recorded spark "$append" "$end"
done
