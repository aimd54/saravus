# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# A DAG run whose token expires between its START and its COMPLETE, then
# one with a renewed token. Then a DAG submits two Spark jobs, one of them
# with token settings of its own.
command rm -f "$OUT"/control/airflow-* "$OUT"/control/spark-*
export AIRFLOW_LINEAGE_URL=http://localhost:5001 AIRFLOW_LINEAGE_ENDPOINT=/api/v1/lineage
dc up -d airflow > "$OUT/up-airflow-intake.log" 2>&1 || die "starting Airflow (see $OUT/up-airflow-intake.log)"
wait_for "Airflow knows the DAG" 300 dag_known

signed team-sales 60
trigger expires
wait_for "the store holds the DAG run's START" 50 stored START token_tasks
wait_for "the store holds the task's START" 50 stored START token_tasks.wait
let_expire
before="$(refusals)"
: > "$OUT/control/airflow-expires"
wait_for "the run succeeds with the expired token" 120 run_is expires success
wait_for "the task's log shows the refusal" 60 task_logged expires "401 Client Error"
wait_for "the scheduler's log shows the refusal" 60 logged airflow "401 Client Error"
wait_for "intake refuses the task's end and the run's" 60 more_refusals "$((before + 1))"
ended "" token_tasks || die "the DAG run ended with the expired token"
ended "" token_tasks.wait || die "the task ended with the expired token"

signed team-sales 600
renewed="$(date +%s)"
: > "$OUT/control/airflow-renewed"
trigger renewed
wait_for "the store holds the second DAG run's end" 120 stored COMPLETE token_tasks "$renewed"
wait_for "the store holds the second task's end" 60 stored COMPLETE token_tasks.wait "$renewed"

touch "$OUT"/control/spark-{injected,own}
airflow dags trigger token_spark --run-id spark > "$OUT/airflow-trigger-spark.log" 2>&1 || die "triggering token_spark"
spark_run_is() { airflow dags list-runs token_spark -o json | json "sys.exit(0 if any(x['state'] == '$1' for x in d) else 1)"; }
wait_for "the Spark jobs succeed" 300 spark_run_is success
[[ -e "$OUT/control/spark-injected.done" && -e "$OUT/control/spark-own.done" ]] || die "a Spark job did not write"
wait_for "the store holds the events of the job with its own settings" 60 stored COMPLETE '%.tokens_own' "$renewed"
! stored COMPLETE '%.tokens_injected' || die "the job with injected settings alone sent its events"
dc exec -T airflow bash -c 'cat /opt/airflow/logs/dag_id=token_spark/run_id=spark/task_id=injected/*.log' > "$OUT/airflow-spark-injected.log"
grep -qF "code: 401" "$OUT/airflow-spark-injected.log" || die "the job with injected settings does not log a 401"
(($(query "SELECT count(*) FROM runs WHERE job_name = 'own' AND parent <> ''") == 1)) || die "the Spark run names no parent"
logged airflow "" || die "reading Airflow's log"
keep_store airflow
unset AIRFLOW_LINEAGE_URL AIRFLOW_LINEAGE_ENDPOINT
dc rm -sf airflow >/dev/null 2>&1 || die "stopping Airflow"
