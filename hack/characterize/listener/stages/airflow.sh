# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# One Airflow task that writes to Trino, failing at its first try. Its
# OpenLineage provider sends to the same recorder, so the case holds what
# both report of the same two queries.
dc build airflow > "$RUN/build-airflow.log" 2>&1 || die "Airflow's image (see $RUN/build-airflow.log)"
dc up -d airflow > "$RUN/up-airflow.log" 2>&1 || die "starting Airflow (see $RUN/up-airflow.log)"
af() { dc exec -T airflow airflow "$@"; }
dag_listed() { af dags list -o plain | grep load_daily >/dev/null; }
wait_for "Airflow lists load_daily" 300 dag_listed
af dags trigger load_daily > "$RUN/airflow-trigger.log" 2>&1 || die "triggering load_daily (see $RUN/airflow-trigger.log)"
run_succeeded() { af dags list-runs load_daily -o json 2>/dev/null | json "[r['state'] for r in d]" | grep success >/dev/null; }
wait_for "the run has succeeded" 300 run_succeeded

# The DAG run's end is the last event Airflow sends.
dag_ended() {
  python3 -I - "$RUN/recordings" <<'PY'
import json, pathlib, sys
events = [json.loads(f.read_bytes()) for f in pathlib.Path(sys.argv[1]).glob("*-airflow.json")]
sys.exit(not any(e["job"]["name"] == "load_daily" and e["eventType"] == "COMPLETE" for e in events))
PY
}
wait_for "Airflow reports the end of the run" 60 dag_ended
sleep 5
keep_case airflow 2
dc rm -sf airflow > "$RUN/down-airflow.log" 2>&1 || die "stopping Airflow"
