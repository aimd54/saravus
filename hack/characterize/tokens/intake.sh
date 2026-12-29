# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# Functions for the engines that send to saravus's intake; sourced by
# run.sh.
query() { dc exec -T postgres psql -U postgres -v ON_ERROR_STOP=1 -At -c "$1"; }

# start_intake: a new Postgres and an intake that is ready.
start_intake() {
  dc rm -sfv intake postgres > /dev/null 2>&1 || die "removing the last intake"
  dc up -d postgres > "$OUT/up-postgres.log" 2>&1 || die "starting Postgres (see $OUT/up-postgres.log)"
  wait_for "Postgres answers" 60 dc exec -T postgres pg_isready -U postgres -h 127.0.0.1
  dc up -d intake > "$OUT/up-intake.log" 2>&1 || die "starting intake (see $OUT/up-intake.log)"
  wait_for "intake is ready" 60 dc exec -T postgres wget -qO- http://127.0.0.1:5001/readyz
}

# signed NAMESPACE SECONDS: put a token in the file that expires after
# SECONDS. EXPIRES is a time at which it has.
# shellcheck disable=SC2154 # run.sh counts version
signed() {
  local value
  value="$("$OUT/bin/issuer" sign -dir "$OUT/keys" -namespace "$1" -for "$2s")" || die "signing a token"
  EXPIRES=$(($(date +%s) + $2 + 1))
  new_version
  printf '%s\n' "$value" > "$OUT/secret/..v$version/token"
  swap "..v$version"
  log "the file holds a token of $1 for $2 s"
}

# answers STATUS: whether intake answers STATUS to an empty event sent
# with the token in the file. A valid token gets 400.
answers() {
  dc exec -T capture python3 -I - "$1" "$(cat "$OUT/secret/token")" <<'PY'
import sys, urllib.error, urllib.request
status, token = sys.argv[1:]
request = urllib.request.Request("http://127.0.0.1:5001/api/v1/lineage", b"{}",
                                 {"Content-Type": "application/json", "Authorization": f"Bearer {token}"})
try:
    got = urllib.request.urlopen(request).status
except urllib.error.HTTPError as e:
    got = e.code
print("intake answered", got)
sys.exit(str(got) != status)
PY
}

# let_expire: wait until the token in the file has expired and intake
# refuses it.
let_expire() {
  answers 400 >/dev/null || die "intake refuses the token before it expires"
  while (($(date +%s) <= EXPIRES)); do sleep 1; done
  answers 401 >/dev/null || die "intake does not refuse the expired token"
  log "the token has expired; intake answers 401"
}

# stored TYPE JOB [SINCE]: whether the store holds an event of TYPE for a
# job whose name is LIKE JOB, received after SINCE, in seconds.
stored() { (($(count_stored "$@") > 0)); }
count_stored() {
  query "SELECT count(*) FROM raw_events, LATERAL (SELECT convert_from(raw, 'UTF8')::jsonb AS e) AS decoded
    WHERE e->>'eventType' = '$1' AND e->'job'->>'name' LIKE '$2' AND received_at > to_timestamp(${3:-0})"
}

# ended OUTCOME JOB: whether the store holds one run of JOB, with OUTCOME;
# an empty OUTCOME is a run that has not ended.
ended() { [[ "$(query "SELECT string_agg(outcome, ',') || '/' || count(*) FROM runs WHERE job_name LIKE '$2'")" == "$1/1" ]]; }

# refusals: how many events intake refused for an expired token.
refusals() {
  dc logs --no-log-prefix intake > "$OUT/intake.log" 2>&1 || die "reading intake's log"
  grep -F '"token refused"' "$OUT/intake.log" | grep -cF 'token is expired' || true
}
more_refusals() { (($(refusals) > $1)); }

# keep_store ENGINE: write what the store holds to .run/tokens.
keep_store() {
  query "SELECT to_char(received_at, 'HH24:MI:SS'), sender, team, e->>'eventType', e->'job'->>'name'
    FROM raw_events, LATERAL (SELECT convert_from(raw, 'UTF8')::jsonb AS e) AS decoded ORDER BY received_at" > "$OUT/$1-stored.txt"
  log "$1: $(wc -l < "$OUT/$1-stored.txt") events stored, $(refusals) refused; see $OUT/$1-stored.txt"
}
