#!/usr/bin/env bash
# Copyright The saravus Authors
# SPDX-License-Identifier: Apache-2.0
#
# Checks that OpenLineage's Java and Python clients load a token provider
# by class name in the pinned engines, and read its file again for every
# event. For each engine it replaces the file while one process keeps
# running, then removes it, empties it and restores it. The tokens are
# dummy strings. What arrived stays in .run/tokens; nothing is written
# into the repository.
#
#   hack/characterize/tokens/run.sh [spark|flink|airflow]...
#
# Without an argument it runs the three engines, one after the other.
set -euo pipefail

TOKENS="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
HERE="$(cd "$TOKENS/.." && pwd)"
RUN="$HERE/.run"
# shellcheck source=../lib.sh
. "$HERE/lib.sh"
set -a
# shellcheck source=../pins.env
. "$HERE/pins.env"
HOST_UID="$(id -u)"
HOST_GID="$(id -g)"
set +a

OUT="$RUN/tokens"
EVENTS="$OUT/capture/events.ndjson"
dc() { docker compose -p saravus-char-token -f "$TOKENS/compose.yaml" --env-file "$HERE/pins.env" "$@"; }

engines=("$@")
((${#engines[@]})) || engines=(spark flink airflow)
for engine in "${engines[@]}"; do
  [[ "$engine" =~ ^(spark|flink|airflow)$ ]] || die "unknown engine $engine"
done

[[ -z "$(dc ps -aq)" ]] || die "the project saravus-char-token has containers already; remove them first"
cleanup() { dc down -v --remove-orphans >/dev/null 2>&1 || true; }
trap cleanup EXIT

command rm -rf "$OUT"
mkdir -p "$OUT"/{capture,control,secret,jars,classes}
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

log "the jars"
fetch spark "$OPENLINEAGE_SPARK_JAR" "$OPENLINEAGE_SPARK_SHA256"
fetch flink "$OPENLINEAGE_FLINK_JAR" "$OPENLINEAGE_FLINK_SHA256"
# One jar serves both engines, though it is compiled against Flink's.
docker run --rm --network none -u "$HOST_UID:$HOST_GID" -v "$TOKENS/java:/src:ro" -v "$RUN/jars/flink:/lib/ol:ro" -v "$OUT:/out" \
  "$POLARIS_BUILDER" sh -c 'javac --release 11 -cp "/lib/ol/*" -d /out/classes /src/saravus/openlineage/*.java &&
    jar cf /out/jars/saravus-openlineage.jar -C /out/classes .' > "$OUT/javac.log" 2>&1 ||
  die "compiling the Java provider (see $OUT/javac.log)"
dc up -d capture > "$OUT/up-capture.log" 2>&1 || die "starting the capture server (see $OUT/up-capture.log)"

for engine in "${engines[@]}"; do
  log "engine $engine"
  # shellcheck source=/dev/null
  . "$TOKENS/$engine.sh"
done
log "done: what arrived is in $EVENTS"
