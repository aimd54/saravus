#!/usr/bin/env bash
# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Records what a Prometheus API and an Iceberg REST catalog answer while a
# stream runs: Flink writes ingest.orders for two minutes, VictoriaMetrics
# scrapes it, vmalert evaluates three rules, and each question saravus may
# ask is put once. The answers go into internal/fixtures/answers. A step
# that does not reach its state fails the run, which then writes nothing
# into the repository.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
RUN="$HERE/.run"
# shellcheck disable=SC2034 # lib.sh reads it
POLARIS="http://127.0.0.1:18181"
# shellcheck source=../lib.sh
. "$HERE/lib.sh"
cat "$HERE/pins.env" "$HERE/answers/pins.env" > "$RUN/answers.env"
dc() {
  docker compose -p saravus-char -f "$HERE/compose.yaml" -f "$HERE/answers/compose.yaml" \
    --env-file "$RUN/answers.env" "$@"
}
set -a
# shellcheck source=/dev/null
. "$RUN/answers.env"
set +a
HOST_UID="$(id -u)"
HOST_GID="$(id -g)"
export HOST_UID HOST_GID
trap 'dc down -v --remove-orphans >/dev/null 2>&1 || true' EXIT

for stage in 00-prepare 10-infra; do
  log "stage $stage"
  # shellcheck source=/dev/null
  . "$HERE/stages/$stage.sh"
done

log "the stream"
dc up -d jobmanager taskmanager victoriametrics vmalert > "$RUN/up-answers.log" 2>&1 || die "starting (see $RUN/up-answers.log)"
VM="http://$(dc port victoriametrics 8428)"
wait_for "VictoriaMetrics answers" 60 curl -fsS "$VM/health"
wait_for "Flink answers" 180 dc exec -T jobmanager ./bin/flink list
dc exec -T jobmanager ./bin/sql-client.sh -f /harness/flink/orders.sql > "$RUN/answers-flink.log" 2>&1 ||
  die "orders.sql (see $RUN/answers-flink.log)"

# One order every second, so each checkpoint commits a snapshot.
orders() {
  local n
  for n in $(seq 1 120); do
    printf '{"order_id": %d, "amount": 10, "order_day": "2026-12-17"}\n' "$n"
    sleep 1
  done
}
orders | dc exec -T kafka /opt/kafka/bin/kafka-console-producer.sh --bootstrap-server kafka:9092 --topic orders ||
  die "producing the orders"
wait_for "ingest.orders holds 120 rows" 120 at_least_rows ingest orders 120

# series QUERY: how many series answer QUERY.
series() { curl -fsS "$VM/api/v1/query" --data-urlencode "query=$1" | json 'len(d["data"]["result"])'; }
at_least_series() { (($(series "$1") >= $2)); }
wait_for "an alert fires" 120 at_least_series 'ALERTS{alertstate="firing"}' 1
wait_for "an alert is pending" 120 at_least_series 'ALERTS{alertstate="pending"}' 1

out="$RUN/answers"
command rm -rf "$out"
mkdir -p "$out/http" "$out/catalog"

# ask DIR/NAME URL [CURL ARGS...]: save the answer, and its status, type
# and size beside it.
ask() {
  local name="$1" url="$2"
  shift 2
  curl -sS -o "$out/$name.json" "$@" "$url" \
    -w '{"status": %{http_code}, "contentType": "%{content_type}", "bytes": %{size_download}}\n' > "$out/$name.meta.json" ||
    die "asking for $name"
}
query() { ask "http/$1" "$VM/api/v1/query" --data-urlencode "query=$2"; }

# shellcheck disable=SC2034 # polaris_api reads it
TOKEN="$(polaris_token)"
query lag 'sum by (stream_job) (flink_taskmanager_job_task_operator_pendingRecords)'
query checkpoints 'max by (stream_job) (flink_jobmanager_job_numberOfCompletedCheckpoints)'
query checkpoint-age 'time() - max by (stream_job) (flink_jobmanager_job_lastCheckpointCompletedTimestamp) / 1000'
query restarts 'max by (stream_job) (flink_jobmanager_job_numRestarts)'
query throughput 'sum by (stream_job) (rate(flink_taskmanager_job_task_operator_numRecordsOut[1m]))'
query alerts ALERTS
# Flink's reporter writes ingest-orders as ingest_orders.
query alerts-by-metric-name 'ALERTS{alertstate="firing", stream_job="ingest_orders"}'
query alerts-by-job-name 'ALERTS{alertstate="firing", stream_job="ingest-orders"}'
query nothing 'ALERTS{stream_job="no-such-job"}'
query refused 'sum by ('
ask http/names "$VM/api/v1/label/__name__/values" -G --data-urlencode 'match[]={stream_job!=""}'

table="$POLARIS/api/catalog/v1/lake/namespaces/ingest/tables"
bearer=(-H "Authorization: Bearer $TOKEN")
ask catalog/config "$POLARIS/api/catalog/v1/config?warehouse=lake" "${bearer[@]}"
ask catalog/table-all "$table/orders?snapshots=all" "${bearer[@]}"
ask catalog/table-refs "$table/orders?snapshots=refs" "${bearer[@]}"
ask catalog/table-missing "$table/nothing" "${bearer[@]}"
ask catalog/table-refused "$table/orders" -H 'Authorization: Bearer not-a-token'
ask catalog/table-anonymous "$table/orders"

user="$(id -un)"
needles=(-needle "$HOME" -needle "$ROOT" -needle "$(uname -n)" -needle "$(uname -r)")
((${#user} < 3)) || needles+=(-needle "$user")
cd "$ROOT" || die "entering $ROOT"
platform="$(uname -s | tr '[:upper:]' '[:lower:]')/$(uname -m), Docker $(docker version --format '{{.Server.Version}}')"
go run ./hack/characterize/manifest write -dir "$out" -events=false -pins "$RUN/answers.env" -platform "$platform" -date "$(date -u +%F)" ||
  die "writing the manifest"
go run ./hack/characterize/manifest scrub -dir "$out" "${needles[@]}" || die "the answers hold values from this workstation"

dest="$ROOT/internal/fixtures/answers"
mkdir -p "$dest"
command rm -rf "$dest/http" "$dest/catalog" "$dest/manifest.json"
command cp -rf "$out/http" "$out/catalog" "$out/manifest.json" "$dest/"
log "installed $(find "$dest" -name '*.meta.json' | wc -l) answers"
