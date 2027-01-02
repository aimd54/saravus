#!/usr/bin/env bash
# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Checks that OpenLineage's Java and Python clients load the token
# providers of senders/ by class name in the pinned engines, and read the
# file again for every event. For each engine it replaces the file while
# one process keeps running, then removes it, empties it and restores it,
# with dummy strings for tokens and a server that keeps what arrives. Then
# the engine sends to saravus's intake with signed tokens that expire and
# are renewed. What arrived stays in .run/tokens.
#
#   hack/characterize/tokens/run.sh [spark|flink|airflow|ends|outage|both]...
#
# Without an argument it runs the three engines, one after the other, and
# writes nothing into the repository. ends records how Flink's jobs end
# and replaces internal/fixtures/ends. outage checks what each client does
# while intake fails, and both what it does with two destinations while one
# of them fails, for the engines in OUTAGE_ENGINES.
set -euo pipefail

TOKENS="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
HERE="$(cd "$TOKENS/.." && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
RUN="$HERE/.run"
: "${POSTGRES_IMAGE:?POSTGRES_IMAGE is not set; run make characterize-tokens}"
# shellcheck source=../lib.sh
. "$HERE/lib.sh"
set -a
# shellcheck source=../pins.env
. "$HERE/pins.env"
HOST_UID="$(id -u)"
HOST_GID="$(id -g)"
AIRFLOW_RETRY='{}'
set +a

OUT="$RUN/tokens"
EVENTS="$OUT/capture/events.ndjson"
compose=(-f "$TOKENS/compose.yaml")
dc() { docker compose -p saravus-char-token "${compose[@]}" --env-file "$HERE/pins.env" "$@"; }

engines=("$@")
((${#engines[@]})) || engines=(spark flink airflow)
for engine in "${engines[@]}"; do
  [[ "$engine" =~ ^(spark|flink|airflow|ends|outage|both)$ ]] || die "unknown engine $engine"
done

[[ -z "$(dc ps -aq)" ]] || die "the project saravus-char-token has containers already; remove them first"
cleanup() { dc down -v --remove-orphans >/dev/null 2>&1 || true; }
trap cleanup EXIT

command rm -rf "$OUT"
mkdir -p "$OUT"/{capture,control,secret,jars,python,bin,keys}
# Spark's own user writes its marks here.
chmod 777 "$OUT/control"
: > "$EVENTS"

# swap DIR: make /secret show DIR's files with one rename, as the kubelet
# does for a projected volume.
swap() {
  ln -s "$1" "$OUT/secret/..data_tmp"
  mv -T "$OUT/secret/..data_tmp" "$OUT/secret/..data"
}
version=0
new_version() { version=$((version + 1)); mkdir "$OUT/secret/..v$version"; }
ln -s ..data/token "$OUT/secret/token"
token() { new_version; printf '%s\n' "$1" > "$OUT/secret/..v$version/token"; swap "..v$version"; log "the file holds $1"; }
no_token() { new_version; swap "..v$version"; log "the file is gone"; }
empty_token() { new_version; : > "$OUT/secret/..v$version/token"; swap "..v$version"; log "the file is empty"; }

# sent ENGINE TOKEN TYPE JOB: whether ENGINE has sent an event of TYPE
# with TOKEN for a job whose name matches the pattern JOB.
sent() {
  python3 -I - "$EVENTS" "$@" <<'PY'
import fnmatch, json, sys
file, engine, token, kind, job = sys.argv[1:]
events = [json.loads(line) for line in open(file)]
sys.exit(not any(e["engine"] == engine and e["authorization"] == f"Bearer {token}"
                 and e["type"] == kind and fnmatch.fnmatchcase(e["job"], job) for e in events))
PY
}
count() { python3 -I -c 'import json, sys; print(sum(json.loads(l)["engine"] == sys.argv[2] for l in open(sys.argv[1])))' "$EVENTS" "$1"; }

# logged SERVICE TEXT: whether SERVICE's log holds TEXT.
logged() { dc logs --no-log-prefix "$1" > "$OUT/$1.log" 2>&1 && grep -qF "$2" "$OUT/$1.log"; }

# only_tokens ENGINE TOKEN...: the engine's events carry these tokens, in
# this order, and none came without one.
only_tokens() {
  python3 -I - "$EVENTS" "$@" <<'PY' || die "$1 did not send exactly the tokens ${*:2}, in order"
import itertools, json, sys
file, engine, *want = sys.argv[1:]
got = [e["authorization"] for e in map(json.loads, open(file)) if e["engine"] == engine]
runs = [(token, len(list(group))) for token, group in itertools.groupby(got)]
print(f"{engine}: " + ", ".join(f"{n} x {token!r}" for token, n in runs))
sys.exit([token for token, _ in runs] != [f"Bearer {token}" for token in want])
PY
}

# shellcheck source=intake.sh
. "$TOKENS/intake.sh"

log "the jars"
fetch spark "$OPENLINEAGE_SPARK_JAR" "$OPENLINEAGE_SPARK_SHA256"
fetch flink "$OPENLINEAGE_FLINK_JAR" "$OPENLINEAGE_FLINK_SHA256"
log "the token providers, saravus and the recorder"
"$ROOT/senders/check.sh" > "$OUT/senders.log" 2>&1 || die "building the token providers (see $OUT/senders.log)"
command cp -f "$ROOT/senders/build/dist/saravus-openlineage.jar" "$OUT/jars/"
command cp -f "$ROOT/senders/build/dist/saravus_openlineage.py" "$OUT/python/"
(cd "$ROOT" && CGO_ENABLED=0 go build -trimpath -o "$OUT/bin/" ./cmd/saravus ./hack/characterize/recorder ./hack/characterize/tokens/issuer) ||
  die "building the binaries"
"$OUT/bin/issuer" keys -dir "$OUT/keys" || die "making the issuer's keys"
dc up -d capture > "$OUT/up-capture.log" 2>&1 || die "starting the capture server (see $OUT/up-capture.log)"

for engine in "${engines[@]}"; do
  log "engine $engine"
  # shellcheck source=/dev/null
  . "$TOKENS/$engine.sh"
  if [[ -f "$TOKENS/$engine-intake.sh" ]]; then
    log "engine $engine, sending to intake"
    start_intake
    # shellcheck source=/dev/null
    . "$TOKENS/$engine-intake.sh"
  fi
done
log "done: what arrived is in $EVENTS"
