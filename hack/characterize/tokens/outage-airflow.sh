# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# Per fault, one DAG run whose task starts during it, and ends during it
# again; first with the client's defaults, then with longer retries.
# shellcheck source=airflow-app.sh
. "$TOKENS/airflow-app.sh"
export AIRFLOW_LINEAGE_URL=http://127.0.0.1:5003 AIRFLOW_LINEAGE_ENDPOINT=/api/v1/lineage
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
for settings in default longer; do
  if [[ "$settings" == longer ]]; then
    export AIRFLOW_RETRY='{"backoff_factor": 1}' AIRFLOW_EMIT_TIMEOUT=40 AIRFLOW_OVERTIME=60
  fi
  dc up -d --build airflow > "$OUT/up-airflow-outage.log" 2>&1 || die "starting Airflow (see $OUT/up-airflow-outage.log)"
  wait_for "Airflow knows the DAG" 300 dag_known
  for spec in "${FAULTS[@]}"; do
    read -r kind seconds <<< "$spec"
    run="$settings-$kind-$seconds"
    name="airflow/$run"
    fault "$name/start" "$kind" "$seconds"
    trigger "$run"
    wait_for "the run $run has started" 120 run_is "$run" running
    settle "$name/start" 20 "$seconds"
    fault "$name/end" "$kind" "$seconds"
    start="$(now)"
    : > "$OUT/control/airflow-$run"
    wait_for "the run $run succeeds" 180 run_is "$run" success
    timed "$name/end" "until the run succeeded" "$start"
    settle "$name/end" 20 "$seconds"
    held "$run" "$name"
  done
  logged airflow "" || die "reading Airflow's log"
  command mv -f "$OUT/airflow.log" "$OUTAGE/airflow-$settings.log"
  dc rm -sf airflow >/dev/null 2>&1 || die "stopping Airflow"
done
unset AIRFLOW_LINEAGE_URL AIRFLOW_LINEAGE_ENDPOINT AIRFLOW_EMIT_TIMEOUT AIRFLOW_OVERTIME
export AIRFLOW_RETRY='{}'
