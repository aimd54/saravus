# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# Functions to run the DAG token_tasks; sourced by the scripts that do.
airflow() { dc exec -T airflow airflow "$@"; }
dag_known() { airflow dags list -o json | json 'sys.exit(0 if any(x["dag_id"] == "token_tasks" for x in d) else 1)'; }
trigger() { airflow dags trigger token_tasks --run-id "$1" --conf "{\"step\": \"$1\"}" > "$OUT/airflow-trigger-$1.log" 2>&1 || die "triggering $1"; }
run_is() { airflow dags list-runs token_tasks -o json | json "sys.exit(0 if any(x['run_id'] == '$1' and x['state'] == '$2' for x in d) else 1)"; }
task_logs() { dc exec -T airflow bash -c "cat /opt/airflow/logs/dag_id=token_tasks/run_id=$1/task_id=wait/*.log" > "$OUT/airflow-task-$1.log"; }
task_logged() { task_logs "$1" && grep -qF "$2" "$OUT/airflow-task-$1.log"; }
