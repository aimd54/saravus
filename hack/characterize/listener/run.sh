#!/usr/bin/env bash
# Copyright The saravus Authors
# SPDX-License-Identifier: Apache-2.0
#
# Records what Trino sends through its HTTP event listener: writes and
# failures from its own client and from an Airflow task, and reads from
# Superset with and without a dashboard's tag. The recordings go into
# internal/fixtures/listener, one directory per case; a run that fails
# writes nothing there.
#
#   hack/characterize/listener/run.sh [--keep] [--only STAGE]
#
# --keep leaves the containers running. --only runs one of trino, airflow
# and superset, and installs nothing.
set -euo pipefail

LISTENER="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
HERE="$(cd "$LISTENER/.." && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
RUN="$HERE/.run/listener"
# shellcheck source=../lib.sh
. "$HERE/lib.sh"

keep=0
stages=(trino airflow superset)
only=""
while (($#)); do
  case "$1" in
    --keep) keep=1 ;;
    --only) only="$2"; stages=("$2"); shift ;;
    *) die "unknown argument $1" ;;
  esac
  shift
done

# The pins this harness reads from ../pins.env; its test reads the list.
USED_PINS="GO_IMAGE TRINO_IMAGE AIRFLOW_IMAGE AIRFLOW_VERSION AIRFLOW_OPENLINEAGE_PROVIDER"

dc() { docker compose -p saravus-char-trino -f "$LISTENER/compose.yaml" --env-file "$RUN/pins.env" "$@"; }
mkdir -p "$RUN"
grep -E "^(${USED_PINS// /|})=" "$HERE/pins.env" > "$RUN/pins.env"
cat "$LISTENER/pins.env" >> "$RUN/pins.env"
HOST_UID="$(id -u)"
HOST_GID="$(id -g)"
export HOST_UID HOST_GID

[[ -z "$(dc ps -aq)" ]] || die "the project saravus-char-trino has containers already; remove them first"
cleanup() {
  if ((keep)); then
    log "containers left running (--keep); stop them with: docker compose -p saravus-char-trino down -v"
  else
    dc down -v --remove-orphans >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

out="$RUN/out"
command rm -rf "$RUN/recordings" "$RUN/mutator" "$RUN/tls" "$out"
mkdir -p "$RUN"/{recordings,mutator,tls} "$out"/{http,log}
# Superset's own user writes there.
chmod 777 "$RUN/mutator"
: > "$RUN/mutator/seen.jsonl"
chmod 666 "$RUN/mutator/seen.jsonl"

log "the certificate and the passwords"
openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj /CN=trino -addext subjectAltName=DNS:trino \
  -keyout "$RUN/tls/key.pem" -out "$RUN/tls/ca.pem" > "$RUN/openssl.log" 2>&1 || die "openssl (see $RUN/openssl.log)"
cat "$RUN/tls/key.pem" "$RUN/tls/ca.pem" > "$RUN/tls/trino.pem"
python3 -I - > "$RUN/tls/password.db" <<'PY'
import hashlib, os
for user in ("alice", "bruno", "chloe", "airflow", "superset"):
    salt = os.urandom(16)
    print(f"{user}:1000:{salt.hex()}:{hashlib.pbkdf2_hmac('sha1', b'characterize', salt, 1000).hex()}")
PY
chmod 644 "$RUN"/tls/*

# events TYPE: how many events of TYPE wait in the recorder's directory.
# Only a completed event has an ioMetadata.
events() {
  python3 -I - "$RUN/recordings" "$1" <<'PY'
import json, pathlib, sys
bodies = [json.loads(f.read_bytes()) for f in pathlib.Path(sys.argv[1]).glob("*-trino.json")]
completed = sum("ioMetadata" in body for body in bodies)
print(completed if sys.argv[2] == "completed" else len(bodies) - completed)
PY
}
arrived() {
  local completed
  completed="$(events completed)"
  ((completed >= $1 && completed == $(events created)))
}
# settle N: wait for N queries' events, and for no other to follow.
settle() {
  wait_for "$1 queries recorded for ${2:-the preparation}" 60 arrived "$1"
  sleep 1
  arrived "$1" || die "events still arrive"
}
# keep_case NAME N: keep what the last N queries or more sent as NAME.
keep_case() {
  settle "$2" "$1"
  mkdir -p "$out/http/$1"
  command mv -f "$RUN/recordings/"* "$out/http/$1/"
}
drop_recordings() { find "$RUN/recordings" -type f -delete; }

# cli USER ARGS...: run Trino's client as USER. The user agent it sends
# names the kernel's release unless os.version is set.
cli() {
  local user="$1"
  shift
  dc exec -T -e TRINO_PASSWORD=characterize -e JAVA_TOOL_OPTIONS=-Dos.version=linux trino \
    trino --server https://trino:8443 --truststore-path /etc/trino/tls/ca.pem --user "$user" --password "$@"
}
# sql USER QUERY: a query that must succeed.
sql() { cli "$1" --execute "$2" > "$RUN/cli.log" 2>&1 || die "$2 (see $RUN/cli.log)"; }
# refused CASE USER TEXT ARGS...: a call that must fail, its message
# holding TEXT; what the client printed is kept.
refused() {
  local name="$1" user="$2" text="$3"
  shift 3
  if cli "$user" "$@" > "$RUN/cli.log" 2>&1; then
    die "$name succeeded"
  fi
  grep -v JAVA_TOOL_OPTIONS "$RUN/cli.log" > "$out/log/$name.txt" || true
  grep -qF "$text" "$out/log/$name.txt" || die "$name failed for another reason (see $out/log/$name.txt)"
}

log "the recorder and Trino"
dc build recorder > "$RUN/build.log" 2>&1 || die "the recorder's image (see $RUN/build.log)"
dc up -d recorder trino > "$RUN/up.log" 2>&1 || die "starting (see $RUN/up.log)"
trino_answers() { cli alice --execute "SELECT 1"; }
wait_for "Trino answers" 300 trino_answers
# Trino can answer a query before its listener is loaded, and then sends
# only that query's end, or nothing.
sql alice "SELECT 'the listener is loaded'"
listener_loaded() { grep -lq 'the listener is loaded' "$RUN"/recordings/*-trino.json && (($(events created) >= 1)); }
wait_for "the listener is loaded" 60 listener_loaded
sleep 2
drop_recordings
sql alice "CREATE SCHEMA lake.sales"
sql alice "CREATE TABLE lake.sales.orders AS SELECT * FROM (VALUES (1, 10, DATE '2026-12-21'), (2, 20, DATE '2026-12-21'), (3, 30, DATE '2026-12-22')) t (order_id, amount, order_day)"
sql alice "CREATE TABLE lake.sales.daily AS SELECT order_day, sum(amount) AS amount FROM lake.sales.orders GROUP BY order_day"
settle 3 "the tables"
drop_recordings

for stage in "${stages[@]}"; do
  log "stage $stage"
  # shellcheck source=/dev/null
  . "$LISTENER/stages/$stage.sh"
done
if [[ -n "$only" ]]; then
  log "what arrived is in $out; nothing installed (--only)"
  exit 0
fi

dc down -v --remove-orphans > "$RUN/down.log" 2>&1 || die "stopping (see $RUN/down.log)"
user="$(id -un)"
needles=(-needle "$HOME" -needle "$ROOT" -needle "$(uname -n)" -needle "$(uname -r)")
((${#user} < 3)) || needles+=(-needle "$user")
platform="$(uname -s | tr '[:upper:]' '[:lower:]')/$(uname -m), Docker $(docker version --format '{{.Server.Version}}')"
cd "$ROOT" || die "entering $ROOT"
go run ./hack/characterize/manifest write -dir "$out" -events=false -pins "$RUN/pins.env" -platform "$platform" -date "$(date -u +%F)" ||
  die "writing the manifest"
go run ./hack/characterize/manifest scrub -dir "$out" "${needles[@]}" || die "the recordings hold values from this workstation"

dest="$ROOT/internal/fixtures/listener"
mkdir -p "$dest"
command rm -rf "$dest/http" "$dest/log" "$dest/manifest.json"
command cp -rf "$out/http" "$out/log" "$out/manifest.json" "$dest/"
log "installed $(find "$dest/http" -mindepth 1 -type d | wc -l) cases"
