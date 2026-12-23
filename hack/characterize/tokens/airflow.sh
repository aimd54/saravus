# Copyright The saravus Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=bash
#
# Three runs of one DAG. The scheduler sends a DAG run's events from one
# pool process it keeps; a task's process forks a child for each event.
# Then the module comes from the plugins folder, and then from nowhere.
airflow() { dc exec -T airflow airflow "$@"; }
dag_known() { airflow dags list -o json | json 'sys.exit(0 if any(x["dag_id"] == "token_tasks" for x in d) else 1)'; }
trigger() { airflow dags trigger token_tasks --run-id "$1" --conf "{\"step\": \"$1\"}" > "$OUT/airflow-trigger-$1.log" 2>&1 || die "triggering $1"; }
run_is() { airflow dags list-runs token_tasks -o json | json "sys.exit(0 if any(x['run_id'] == '$1' and x['state'] == '$2' for x in d) else 1)"; }
task_logs() { dc exec -T airflow bash -c "cat /opt/airflow/logs/dag_id=token_tasks/run_id=$1/task_id=wait/*.log" > "$OUT/airflow-task-$1.log"; }
task_logged() { task_logs "$1" && grep -qF "$2" "$OUT/airflow-task-$1.log"; }
# pool: the process ID and start time of the pool process, the scheduler's
# child that keeps the scheduler's own command line.
pool() { dc exec -T airflow python -I -c '
import psutil
def scheduler(p): return p.info["cmdline"][-2:-1] == ["/home/airflow/.local/bin/airflow"] and p.info["cmdline"][-1] == "scheduler"
found = {p.pid: p for p in psutil.process_iter(["cmdline", "ppid"]) if scheduler(p)}
for p in found.values():
    if p.info["ppid"] in found: print(p.pid, p.create_time())'; }

token airflow-token-1
dc up -d --build airflow > "$OUT/up-airflow.log" 2>&1 || die "starting Airflow (see $OUT/up-airflow.log)"
wait_for "Airflow knows the DAG" 300 dag_known
dc exec -T airflow python -c '
from importlib.metadata import version
for name in ("apache-airflow", "apache-airflow-providers-openlineage", "openlineage-python"): print(name, version(name))
' > "$OUT/airflow-versions.log" 2>&1 || die "reading the versions (see $OUT/airflow-versions.log)"

trigger first
wait_for "the DAG run starts with the first token" 120 sent airflow airflow-token-1 START token_tasks
wait_for "the task starts with the first token" 120 sent airflow airflow-token-1 START token_tasks.wait
pool > "$OUT/airflow-pool-before.txt"
token airflow-token-2
: > "$OUT/control/airflow-first"
wait_for "the task completes with the second token" 120 sent airflow airflow-token-2 COMPLETE token_tasks.wait
wait_for "the DAG run completes with the second token" 120 sent airflow airflow-token-2 COMPLETE token_tasks
wait_for "the first run succeeds" 120 run_is first success

no_token
trigger missing
wait_for "the task's log says the file is missing" 120 task_logged missing "No such file or directory: '/secret/token'"
empty_token
: > "$OUT/control/airflow-missing"
wait_for "the second run succeeds" 120 run_is missing success
task_logged missing "the token file /secret/token is empty" || die "the task's log does not say that the file is empty"
wait_for "the scheduler logs the missing file" 60 logged airflow "No such file or directory: '/secret/token'"
wait_for "the scheduler logs the empty file" 60 logged airflow "the token file /secret/token is empty"

token airflow-token-3
: > "$OUT/control/airflow-restored"
trigger restored
wait_for "the third run succeeds" 120 run_is restored success
wait_for "the task sends the restored token" 60 sent airflow airflow-token-3 COMPLETE token_tasks.wait
pool > "$OUT/airflow-pool-after.txt"
[[ "$(wc -l < "$OUT/airflow-pool-before.txt")" == 1 ]] || die "the scheduler has not one pool process (see $OUT/airflow-pool-before.txt)"
cmp "$OUT/airflow-pool-before.txt" "$OUT/airflow-pool-after.txt" || die "the scheduler's pool process changed"
task_logs restored
logged airflow "" || die "reading Airflow's log"
only_tokens airflow airflow-token-1 airflow-token-2 airflow-token-3
dc rm -sf airflow >/dev/null 2>&1 || die "stopping Airflow"

# place NAME PYTHONPATH PLUGINS: start Airflow with the module's folder
# given as either, or as neither, and run the DAG once.
place() {
  export PROVIDER_PYTHONPATH="$2" PROVIDER_PLUGINS="$3"
  dc up -d airflow > "$OUT/up-airflow-$1.log" 2>&1 || die "starting Airflow (see $OUT/up-airflow-$1.log)"
  wait_for "Airflow knows the DAG" 300 dag_known
  : > "$OUT/control/airflow-$1"
  trigger "$1"
  wait_for "the run $1 succeeds" 120 run_is "$1" success
}
token airflow-token-4
place plugins "" /harness/python
wait_for "the task sends its event with the module in the plugins folder" 60 sent airflow airflow-token-4 COMPLETE token_tasks.wait
wait_for "the scheduler sends its event with the module in the plugins folder" 60 sent airflow airflow-token-4 COMPLETE token_tasks
dc rm -sf airflow >/dev/null 2>&1 || die "stopping Airflow"
before="$(count airflow)"
place nowhere "" /opt/airflow/plugins
wait_for "the scheduler logs the missing module" 60 logged airflow "No module named 'saravus_openlineage'"
task_logs nowhere
log "without the module: the run succeeds, $(($(count airflow) - before)) events"
unset PROVIDER_PYTHONPATH PROVIDER_PLUGINS
dc rm -sf airflow >/dev/null 2>&1 || die "stopping Airflow"
