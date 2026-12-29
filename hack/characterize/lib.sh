# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# Functions the characterization stages share; sourced by run.sh.

log() { printf 'characterize: %s\n' "$*" >&2; }
die() { log "FAILED: $*"; exit 1; }

dc() { docker compose -p saravus-char -f "$HERE/compose.yaml" --env-file "$HERE/pins.env" "$@"; }

# wait_for WHAT SECONDS CMD...: run CMD every two seconds until it
# succeeds; fail the run if it has not within SECONDS.
wait_for() {
  local what="$1" limit="$2"
  shift 2
  local deadline=$((SECONDS + limit))
  until "$@" >/dev/null 2>&1; do
    ((SECONDS < deadline)) || die "$what: not reached within ${limit}s"
    sleep 2
  done
  log "$what: reached"
}

# json EXPR: print EXPR, a Python expression over d, the JSON on stdin.
json() { python3 -I -c "import json, sys; d = json.load(sys.stdin); print($1)"; }

# fetch SUBDIR URL SHA256: download URL into .run/jars/SUBDIR once, and
# check its digest every time.
fetch() {
  local dir="$RUN/jars/$1"
  local file
  file="$dir/$(basename "$2")"
  mkdir -p "$dir"
  if [[ ! -f "$file" ]]; then
    curl -fsSL -o "$file.part" "$2"
    command mv -f "$file.part" "$file"
  fi
  echo "$3  $file" | sha256sum -c --quiet - || die "$file: its digest differs from pins.env"
}

polaris_token() {
  curl -fsS "$POLARIS/api/catalog/v1/oauth/tokens" \
    -d grant_type=client_credentials -d client_id=root -d client_secret=s3cr3t \
    -d scope=PRINCIPAL_ROLE:ALL | json 'd["access_token"]'
}

# polaris_api METHOD PATH [BODY]: print the answer; log it if it is an error.
polaris_api() {
  local out args=(-sS --fail-with-body -X "$1" -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json')
  [[ $# -ge 3 ]] && args+=(-d "$3")
  if ! out="$(curl "${args[@]}" "$POLARIS$2")"; then
    log "$1 $2: $out"
    return 1
  fi
  printf '%s\n' "$out"
}

# table_rows NS TABLE: the current snapshot's total-records, 0 before any.
table_rows() {
  polaris_api GET "/api/catalog/v1/lake/namespaces/$1/tables/$2" | json '
next((s["summary"].get("total-records", "0") for s in d["metadata"].get("snapshots", [])
      if s["snapshot-id"] == d["metadata"].get("current-snapshot-id")), "0")'
}

at_least_rows() {
  local n
  n="$(table_rows "$1" "$2")" || return 1
  ((n >= $3))
}

# recorded ENGINE: how many bodies ENGINE has sent so far.
recorded() { find "$RUN/recordings" -maxdepth 1 -name "*-$1.json" | wc -l; }

at_least_recorded() { (($(recorded "$1") >= $2)); }

# run_recorded ENGINE JOB TYPE: whether one run of JOB has both a START and
# a TYPE event among the bodies ENGINE has sent.
run_recorded() {
  python3 -I - "$RUN/recordings" "$@" <<'PY'
import json, pathlib, sys
recordings, engine, job, last = sys.argv[1:]
runs = {}
for body in pathlib.Path(recordings).glob(f"*-{engine}.json"):
    event = json.loads(body.read_bytes())
    if event["job"]["name"] == job:
        runs.setdefault(event["run"]["runId"], set()).add(event["eventType"])
sys.exit(not any({"START", last} <= types for types in runs.values()))
PY
}
