#!/usr/bin/env bash
# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Runs saravus relay beside a real Trino that authenticates its users,
# with a real intake and Postgres behind it, and checks the rows that
# writes, failures, refused users and tagged reads leave. Nothing is
# recorded into the fixtures. Docker; a few minutes.
#
#   hack/characterize/listener/relay.sh [--keep]
#
# --keep leaves the containers running. PROJECT names the Compose project.
set -euo pipefail

LISTENER="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
HERE="$(cd "$LISTENER/.." && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
# Trino's certificate is where ../compose.yaml mounts it from.
RUN="$HERE/.run/listener"
OUT="$HERE/.run/relay"
PROJECT="${PROJECT:-saravus-char-relay}"
# shellcheck source=../lib.sh
. "$HERE/lib.sh"
# shellcheck source=lib.sh
. "$LISTENER/lib.sh"

keep=0
case "${1:-}" in
  "") ;;
  --keep) keep=1 ;;
  *) die "unknown argument $1" ;;
esac

dc() { docker compose -p "$PROJECT" -f "$LISTENER/compose.yaml" -f "$LISTENER/relay/compose.yaml" --env-file "$OUT/pins.env" "$@"; }
mkdir -p "$RUN"/{recordings,mutator,tls} "$OUT"
cat "$HERE/pins.env" "$LISTENER/pins.env" > "$OUT/pins.env"
sed -n 's/^POSTGRES_IMAGE := /POSTGRES_IMAGE=/p' "$ROOT/Makefile" >> "$OUT/pins.env"
HOST_UID="$(id -u)"
HOST_GID="$(id -g)"
export HOST_UID HOST_GID

[[ -z "$(dc ps -aq)" ]] || die "the project $PROJECT has containers already; remove them first"
cleanup() {
  dc logs --no-log-prefix relay > "$OUT/relay.log" 2>&1 || true
  dc logs --no-log-prefix intake > "$OUT/intake.log" 2>&1 || true
  if ((keep)); then
    log "containers left running (--keep); stop them with: docker compose -p $PROJECT down -v"
  else
    dc down -v --remove-orphans >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

log "the binary, a signing key and the relay's token"
(cd "$ROOT" && CGO_ENABLED=0 go build -trimpath -o "$OUT/saravus" ./cmd/saravus) || die "building saravus"
command cp -f "$LISTENER/relay/intake.yaml" "$LISTENER/relay/relay.yaml" "$OUT/"
prepare_users
openssl genrsa -out "$OUT/key.pem" 2048 2> "$OUT/openssl.log" || die "openssl (see $OUT/openssl.log)"
python3 -I - "$OUT" <<'PY'
import base64, json, pathlib, subprocess, sys, time
out = pathlib.Path(sys.argv[1])
b64 = lambda b: base64.urlsafe_b64encode(b).rstrip(b"=").decode()
openssl = lambda *a, **k: subprocess.run(["openssl", *a], check=True, capture_output=True, **k).stdout
modulus = bytes.fromhex(openssl("rsa", "-in", out / "key.pem", "-noout", "-modulus").decode().strip().split("=")[1])
key = {"kty": "RSA", "kid": "relay", "alg": "RS256", "use": "sig", "n": b64(modulus), "e": "AQAB"}
(out / "jwks.json").write_text(json.dumps({"keys": [key]}))
now = int(time.time())
claims = {"iss": "https://kubernetes.internal", "aud": ["saravus"], "sub": "system:serviceaccount:trino:saravus-relay",
          "iat": now, "nbf": now - 60, "exp": now + 7200, "kubernetes.io": {"namespace": "trino"}}
signed = ".".join(b64(json.dumps(part).encode()) for part in ({"alg": "RS256", "kid": "relay", "typ": "JWT"}, claims))
signature = openssl("dgst", "-sha256", "-sign", out / "key.pem", input=signed.encode())
(out / "token").write_text(signed + "." + b64(signature))
PY

# db QUERY: rows of the store, tab separated.
db() { dc exec -T postgres psql -U postgres -AtF ' | ' -c "$1"; }
# status: the relay's counts. The image's wget runs in Trino's namespace.
status() { dc exec -T relay wget -qO- http://127.0.0.1:8082/status; }
count() { status | json "d['counts']['$1']"; }
counted() { [[ "$(count "$1")" == "$2" ]]; }
# runs JOB: outcome, error and rows of a job's runs, oldest first.
runs() { db "SELECT outcome, error, output_rows FROM runs WHERE job_name = '$1' ORDER BY started_at"; }
# expect WHAT GOT WANT: say what was found, and stop unless it is WANT.
expect() {
  [[ "$2" == "$3" ]] || die "$1:
got:
$2
want:
$3"
  printf '%s:\n%s\n\n' "$1" "${2:-(nothing)}" | sed '2,$s/^\(.\)/    \1/' | tee -a "$OUT/evidence.txt"
}
# fails USER TEXT ARGS...: a call that must fail, its message holding TEXT.
fails() {
  local user="$1" text="$2"
  shift 2
  if cli "$user" "$@" > "$RUN/cli.log" 2>&1; then die "a query that must fail succeeded: $*"; fi
  grep -qF "$text" "$RUN/cli.log" || die "a query failed for another reason (see $RUN/cli.log)"
}
: > "$OUT/evidence.txt"

log "Trino, Postgres, intake and the relay"
dc up -d trino postgres > "$OUT/up.log" 2>&1 || die "starting (see $OUT/up.log)"
wait_for "Postgres answers" 60 dc exec -T postgres pg_isready -U postgres -h 127.0.0.1
dc up -d intake relay >> "$OUT/up.log" 2>&1 || die "starting (see $OUT/up.log)"
wait_for "the relay answers" 60 status
trino_answers() { cli alice --execute "SELECT 1"; }
wait_for "Trino answers" 300 trino_answers
# Trino can answer a query before its listener is loaded.
unrecorded_some() { (($(count unrecorded) >= 1)); }
listener_loaded() { cli alice --execute "SELECT 1" && unrecorded_some; }
wait_for "the listener is loaded" 60 listener_loaded

insert="INSERT INTO lake.sales.daily SELECT order_day, sum(amount) FROM lake.sales.orders GROUP BY order_day"
failing="INSERT INTO lake.sales.daily SELECT order_day, sum(amount) / (count(*) - count(*)) FROM lake.sales.orders GROUP BY order_day"
info='{"dag_id": "load_daily", "task_id": "insert_daily", "dag_run_id": "manual", "try_number": "1"}'
ok="complete |  | 2"

sql alice "CREATE SCHEMA lake.sales"
sql alice "CREATE TABLE lake.sales.orders AS SELECT * FROM (VALUES (1, 10, DATE '2026-12-21'), (2, 20, DATE '2026-12-21'), (3, 30, DATE '2026-12-22')) t (order_id, amount, order_day)"
sql alice "CREATE TABLE lake.sales.daily (order_day date, amount bigint) WITH (format_version = 2)"
sql alice "ALTER TABLE lake.sales.orders EXECUTE optimize"
wait_for "the tables' queries" 30 counted sent 1
expect "CREATE TABLE and OPTIMIZE leave no job" "$(db "SELECT name FROM jobs ORDER BY 1")" "alice/lake.sales.orders"

sql alice "$insert"
wait_for "a write" 30 counted sent 2
expect "a write" "$(db "SELECT namespace, name, team, integration, kind FROM jobs WHERE name = 'alice/lake.sales.daily'")
$(runs alice/lake.sales.daily)
$(db "SELECT access, dataset_namespace, dataset_name FROM edges WHERE job_name = 'alice/lake.sales.daily' ORDER BY 1")" \
"trino | alice/lake.sales.daily | team-sales | TRINO | batch
$ok
reads | iceberg://lakehouse | lake.sales.orders
writes | iceberg://lakehouse | lake.sales.daily"

fails alice "Division by zero" --execute "$failing"
sql alice "$insert"
wait_for "a failure, then a success" 30 counted sent 4
expect "a failure, then a success, of one job" "$(runs alice/lake.sales.daily)" "$ok
fail | DIVISION_BY_ZERO (USER_ERROR) | 
$ok"

# Trino takes a NUL in a table's name, and reports a name too long for its
# files as it was written. Intake would refuse both, and nobody else's
# write may wait behind them.
printf 'CREATE TABLE lake.sales."a\0b" AS SELECT 1 AS n;' | cli alice --file /dev/stdin > "$RUN/cli.log" 2>&1 ||
  die "a table with a NUL in its name (see $RUN/cli.log)"
fails alice "Error" --execute "CREATE TABLE lake.sales.\"$(printf 'x%.0s' {1..3000})\" AS SELECT 1 AS n"
sql bruno "$insert"
wait_for "a user in two teams, soon after two refused names" 10 counted sent 5
expect "names intake refuses are counted and not sent" "$(count unstorable) unstorable, $(count refused) refused
$(db "SELECT name FROM jobs ORDER BY 1")" "2 unstorable, 0 refused
alice/lake.sales.daily
alice/lake.sales.orders
bruno/lake.sales.daily"
expect "a user in two teams" "$(db "SELECT name, team FROM jobs WHERE name LIKE 'bruno/%'")" "bruno/lake.sales.daily | unowned"

cli airflow --client-info "$info" --execute "$insert" > "$RUN/cli.log" 2>&1 || die "the task's insert (see $RUN/cli.log)"
wait_for "a task's write" 30 counted sent 6
unproven="$(count unproven)"
fails alice "cannot impersonate" --session-user airflow --client-info "$info" --execute "$insert"
fails alice "cannot impersonate" --session-user bruno --execute "$insert"
wait_for "two refused impersonations" 30 counted unproven $((unproven + 2))
expect "refused impersonations leave the claimed users' jobs alone" "$(count queued)
$(db "SELECT name, team, (SELECT count(*) FROM runs WHERE job_name = name) FROM jobs WHERE name LIKE 'airflow/%' OR name LIKE 'bruno/%' ORDER BY 1")" \
"6
airflow/load_daily/insert_daily | team-sales | 1
bruno/lake.sales.daily | unowned | 1"

# Two charts of one dashboard read one table; alice sends the same tag.
mistagged="$(count mistagged)"
for _ in 1 2; do
  cli superset --client-tags superset.dashboard=12 --execute "SELECT order_day, amount FROM lake.sales.daily" > "$RUN/cli.log" 2>&1 || die "a tagged read (see $RUN/cli.log)"
done
cli alice --client-tags superset.dashboard=12 --execute "SELECT order_day FROM lake.sales.orders" > "$RUN/cli.log" 2>&1 || die "alice's tagged read (see $RUN/cli.log)"
wait_for "tagged reads" 30 counted sent 7
wait_for "alice's tag refused" 30 counted mistagged $((mistagged + 1))
expect "tagged reads" "$(db "SELECT j.namespace, j.name, j.team, j.kind, e.access, e.dataset_name FROM jobs j JOIN edges e ON e.job_name = j.name WHERE j.namespace = 'dashboards'")
$(count throttled) not sent again" "dashboards | Revenue (12) | team-sales | dashboard | reads | lake.sales.daily
1 not sent again"

# What a statement that changes rows reads.
reads() { db "SELECT dataset_name FROM edges WHERE job_name = '$1' AND access = 'reads' ORDER BY 1"; }
sql chloe "MERGE INTO lake.sales.daily d USING (SELECT order_day, amount FROM lake.sales.orders) o ON d.order_day = o.order_day AND d.amount = -1 WHEN MATCHED THEN UPDATE SET amount = o.amount"
sql chloe "UPDATE lake.sales.daily SET amount = amount + 1 WHERE amount > 5"
sql chloe "DELETE FROM lake.sales.daily WHERE amount > 1000"
wait_for "MERGE, UPDATE and DELETE" 30 counted sent 10
expect "MERGE, UPDATE and DELETE do not read their target" "$(reads chloe/lake.sales.daily)" "lake.sales.orders"
sql superset "MERGE INTO lake.sales.daily d USING (SELECT order_day, max(amount) AS amount FROM lake.sales.daily GROUP BY order_day) o ON d.order_day = o.order_day AND d.amount = -1 WHEN MATCHED THEN UPDATE SET amount = o.amount"
wait_for "a MERGE that reads its target" 30 counted sent 11
expect "unless the statement reads it" "$(reads superset/lake.sales.daily)" "lake.sales.daily"

took() {
  local began
  began="$(date +%s%N)"
  sql alice "$insert"
  echo $((($(date +%s%N) - began) / 1000000))
}
up="$(took)"
wait_for "intake up" 30 counted sent 12
before="$(runs alice/lake.sales.daily | wc -l)"
dc stop intake >> "$OUT/up.log" 2>&1
down="$(took)"
wait_for "the query waiting in the relay" 30 counted queued 13
expect "with intake down, nothing more is recorded" "$(runs alice/lake.sales.daily | wc -l)" "$before"
((down < up + 3000)) || die "the insert took $down ms with intake down, and $up ms with it up"
echo "an insert took $up ms with intake up and $down ms with it down, client start included" | tee -a "$OUT/evidence.txt"
dc start intake >> "$OUT/up.log" 2>&1
wait_for "the waiting query" 90 counted sent 13
expect "and once it is back the query arrives" "$(runs alice/lake.sales.daily | wc -l)" "$((before + 1))"

# Trino's own retry covers a restart of the relay.
dc stop relay >> "$OUT/up.log" 2>&1
expect "the relay stops cleanly" "$(docker inspect -f '{{.State.ExitCode}}' "$(dc ps -aq relay)")" 0
sql alice "$insert"
sleep 2
dc start relay >> "$OUT/up.log" 2>&1
wait_for "the query Trino sent again" 90 counted sent 1
expect "a query that ended while the relay was down" "$(runs alice/lake.sales.daily | wc -l)" "$((before + 2))"

for word in characterize SELECT "INSERT INTO" dag_run_id "$(cat "$OUT/token")"; do
  if dc logs --no-log-prefix relay 2>&1 | grep -qF -- "$word"; then die "the relay's log holds a value it must not"; fi
done
log "every check passed; what was found is in $OUT/evidence.txt"
