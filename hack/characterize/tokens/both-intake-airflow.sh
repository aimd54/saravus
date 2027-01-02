# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# The settings are those of both-airflow.sh's second pass.
# shellcheck source=airflow-app.sh
. "$TOKENS/airflow-app.sh"
signed team-sales 3000
export AIRFLOW_RETRY='{"backoff_factor": 1, "read": 1}' AIRFLOW_EMIT_TIMEOUT=40 AIRFLOW_OVERTIME=60
dc up -d --build airflow > "$OUT/up-airflow-both-intake.log" 2>&1 || die "starting Airflow (see $OUT/up-airflow-both-intake.log)"
wait_for "Airflow knows the DAG" 300 dag_known
airflow_case() {
  : > "$OUT/control/airflow-$1"
  trigger "$1"
  wait_for "the run $1 succeeds" 240 run_is "$1" success
  sleep 45 # the scheduler may still be retrying the DAG run's last event
}
# The jobs have the same names in every DAG run: an event belongs to the
# case when one of its run's events names the DAG run.
picks() { echo "e['run']['runId'] in {f['run']['runId'] for f in events if '\"run_id\": \"$1\"' in json.dumps(f)}"; }
export TYPES="COMPLETE COMPLETE START START"
three_times airflow_case

command rm -f "$OUT"/control/spark-{injected,own}*
touch "$OUT"/control/spark-{injected,own}
airflow dags trigger token_spark --run-id spark > "$OUT/airflow-trigger-both-spark.log" 2>&1 || die "triggering token_spark"
spark_succeeded() { airflow dags list-runs token_spark -o json | json "sys.exit(0 if any(x['state'] == 'success' for x in d) else 1)"; }
wait_for "the Spark jobs succeed" 300 spark_succeeded
picks() { echo "e['job']['name'].endswith('.tokens_$1')"; }
export TYPES="COMPLETE RUNNING RUNNING START"
wait_for "Marquez has the events of the job with injected settings" 60 holds marquez injected
[[ -z "$(held_by intake injected)" ]] || die "intake has the events of the job with injected settings"
dc exec -T airflow bash -c 'cat /opt/airflow/logs/dag_id=token_spark/run_id=spark/task_id=injected/*.log' > "$OUT/airflow-both-injected.log"
grep -qF "code: 401" "$OUT/airflow-both-injected.log" || die "the job with injected settings does not log a 401"
logged airflow "" || die "reading Airflow's log"
unset AIRFLOW_EMIT_TIMEOUT AIRFLOW_OVERTIME
export AIRFLOW_RETRY='{}'
dc rm -sf airflow >/dev/null 2>&1 || die "stopping Airflow"
