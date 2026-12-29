# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# Flink streams sixteen orders into ingest.orders, then is cancelled; a
# second job fails on a division by zero.
dc up -d jobmanager taskmanager > "$RUN/up-flink.log" 2>&1 || die "starting Flink (see $RUN/up-flink.log)"
flink() { dc exec -T jobmanager ./bin/flink "$@"; }
wait_for "Flink answers" 180 flink list

CHAR_DAYS=()
for back in 3 2 1 0; do
  CHAR_DAYS+=("$(date -u -d "-$back day" +%F)")
done
: > "$RUN/orders.ndjson"
n=0
for day in "${CHAR_DAYS[@]}"; do
  for amount in 10 20 30 40; do
    n=$((n + 1))
    printf '{"order_id": %d, "amount": %d, "order_day": "%s"}\n' "$n" "$amount" "$day" >> "$RUN/orders.ndjson"
  done
done
dc exec -T kafka /opt/kafka/bin/kafka-console-producer.sh --bootstrap-server kafka:9092 --topic orders \
  < "$RUN/orders.ndjson" || die "producing the orders"

# submit FILE LOG: run a SQL file; print the job ID it started.
submit() {
  dc exec -T jobmanager ./bin/sql-client.sh -f "/harness/flink/$1" > "$RUN/$2" 2>&1 || die "$1 (see $RUN/$2)"
  local id
  id="$(grep -oE '[Jj]ob ID: [0-9a-f]{32}' "$RUN/$2" | tail -n1 | grep -oE '[0-9a-f]{32}')" || die "$1 started no job (see $RUN/$2)"
  echo "$id"
}
job_is() { flink list -a | grep "$1" | grep -F "($2)" >/dev/null; }

job="$(submit orders.sql flink-orders.log)"
wait_for "ingest.orders holds 16 rows" 300 at_least_rows ingest orders 16
flink cancel "$job" > "$RUN/flink-cancel.log" 2>&1 || die "cancelling $job"
wait_for "ingest-orders is cancelled" 60 job_is "$job" CANCELED

failing="$(submit orders-failing.sql flink-failing.log)"
wait_for "ingest-orders-failing has failed" 180 job_is "$failing" FAILED

wait_for "ingest-orders' run is recorded from START to ABORT" 60 run_recorded flink ingest-orders ABORT
wait_for "ingest-orders-failing's run is recorded from START to FAIL" 60 run_recorded flink ingest-orders-failing FAIL
dc logs --no-log-prefix jobmanager > "$RUN/flink-jobmanager.log" 2>&1
grep -q '"eventType":"ABORT"' "$RUN/flink-jobmanager.log" || die "Flink's console transport wrote no event"
