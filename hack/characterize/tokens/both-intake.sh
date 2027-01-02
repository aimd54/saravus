# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# Each engine sends to saravus's intake and to Marquez: once with both up,
# once with intake stopped and once with Marquez stopped. Then Airflow
# submits a Spark job to which it adds both destinations.
export SARAVUS_URL=http://127.0.0.1:5001 OTHER_URL=http://127.0.0.1:5005

marquez_up() {
  dc up -d marquez > "$OUT/up-marquez.log" 2>&1 || die "starting Marquez (see $OUT/up-marquez.log)"
  wait_for "Marquez answers" 120 dc exec -T postgres wget -qO- http://127.0.0.1:5005/api/v1/namespaces
}
intake_up() {
  dc up -d intake > "$OUT/up-intake.log" 2>&1 || die "starting intake (see $OUT/up-intake.log)"
  wait_for "intake is ready" 60 dc exec -T postgres wget -qO- http://127.0.0.1:5001/readyz
}
# held_by intake|marquez CASE: the run ID and type of each event of CASE
# that it holds, sorted. picks, which each engine's script defines, prints a
# Python expression that is true of such an event e among events.
held_by() {
  if [[ "$1" == intake ]]; then
    query "SELECT coalesce(json_agg(convert_from(raw, 'UTF8')::json), '[]') FROM raw_events"
  else
    dc exec -T postgres wget -qO- 'http://127.0.0.1:5005/api/v1/events/lineage?limit=1000' | json 'json.dumps(d["events"])'
  fi | python3 -I -c "import json, sys
events = json.load(sys.stdin)
for e in events:
    if $(picks "$2"): print(e['run']['runId'], e['eventType'])" | sort
}
# holds WHERE CASE: whether WHERE holds exactly the types in TYPES.
holds() { [[ "$(held_by "$1" "$2" | cut -d' ' -f2 | sort | xargs)" == "$TYPES" ]]; }
# three_times RUN: call RUN with both_up, intake_down and marquez_down, and
# check which of the two holds its events.
three_times() {
  "$1" both_up
  wait_for "intake has every event of both_up" 60 holds intake both_up
  wait_for "Marquez has every event of both_up" 60 holds marquez both_up
  diff <(held_by intake both_up) <(held_by marquez both_up) >&2 || die "intake and Marquez hold different runs"
  dc stop intake > /dev/null 2>&1 || die "stopping intake"
  "$1" intake_down
  intake_up
  wait_for "Marquez has every event of intake_down" 90 holds marquez intake_down
  [[ -z "$(held_by intake intake_down)" ]] || die "intake has events sent while it was stopped"
  dc stop marquez > /dev/null 2>&1 || die "stopping Marquez"
  "$1" marquez_down
  marquez_up
  wait_for "intake has every event of marquez_down" 90 holds intake marquez_down
  [[ -z "$(held_by marquez marquez_down)" ]] || die "Marquez has events sent while it was stopped"
}

query "CREATE ROLE marquez LOGIN SUPERUSER PASSWORD 'marquez'" > /dev/null || die "creating Marquez's role"
query "CREATE DATABASE marquez OWNER marquez" > /dev/null || die "creating Marquez's database"
marquez_up
for sender in ${OUTAGE_ENGINES:-spark flink airflow}; do
  log "saravus and Marquez, $sender"
  # shellcheck source=/dev/null
  . "$TOKENS/both-intake-$sender.sh"
done
query "SELECT e->>'producer', e->'job'->>'name', e->>'eventType'
  FROM raw_events, LATERAL (SELECT convert_from(raw, 'UTF8')::jsonb AS e) AS decoded ORDER BY received_at" > "$OUT/both-intake-stored.txt"
dc rm -sf marquez >/dev/null 2>&1 || die "stopping Marquez"
unset SARAVUS_URL OTHER_URL
