# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# Per case, one DAG run whose task starts during it, and ends during it
# again; first with the client's defaults, then with bounded retries and
# more time for both destinations.
# shellcheck source=airflow-app.sh
. "$TOKENS/airflow-app.sh"
for settings in default bounded; do
  if [[ "$settings" == bounded ]]; then
    export AIRFLOW_RETRY='{"backoff_factor": 1, "read": 1}' AIRFLOW_EMIT_TIMEOUT=40 AIRFLOW_OVERTIME=60
  fi
  dc up -d --build airflow > "$OUT/up-airflow-both.log" 2>&1 || die "starting Airflow (see $OUT/up-airflow-both.log)"
  wait_for "Airflow knows the DAG" 300 dag_known
  for case in "${CASES[@]}"; do
    run="$settings-$case"
    name="airflow/$run"
    fault "$name/start" "$case"
    trigger "$run"
    wait_for "the run $run has started" 120 run_is "$run" running
    settle "$name/start" 20
    fault "$name/end" "$case"
    start="$(now)"
    : > "$OUT/control/airflow-$run"
    wait_for "the run $run succeeds" 180 run_is "$run" success
    timed "$name/end" "until the run succeeded" "$start"
    settle "$name/end" 20
    held "$run" "$name"
  done
  logged airflow "" || die "reading Airflow's log"
  command mv -f "$OUT/airflow.log" "$OUTAGE/airflow-$settings.log"
  dc rm -sf airflow >/dev/null 2>&1 || die "stopping Airflow"
done
unset AIRFLOW_EMIT_TIMEOUT AIRFLOW_OVERTIME
export AIRFLOW_RETRY='{}'
