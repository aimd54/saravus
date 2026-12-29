# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# What each engine's client does while intake answers 503 or 429, or
# refuses connections, for 4 or 18 seconds from its first request, and how
# long that holds the engine. The outcomes must be those of outage.txt.
OUTAGE="$OUT/outage"
mkdir -p "$OUTAGE"
: > "$OUTAGE/attempts.ndjson"
: > "$OUTAGE/timings.txt"
token outage-token
dc up -d outage > "$OUT/up-outage.log" 2>&1 || die "starting the failing server (see $OUT/up-outage.log)"

# fault NAME KIND SECONDS: have the server fail from the next request on.
fault() {
  printf '%s\n' "$*" > "$OUTAGE/fault.part"
  command mv -f "$OUTAGE/fault.part" "$OUTAGE/fault"
  until [[ "$(cat "$OUTAGE/armed" 2>/dev/null)" == "$1" ]]; do sleep 0.1; done
}
now() { date +%s%3N; }
# timed NAME WHAT START: note the seconds since START, from now.
timed() {
  local ms=$(($(now) - $3))
  printf '%s %s took %d.%d s\n' "$1" "$2" $((ms / 1000)) $((ms % 1000 / 100)) >> "$OUTAGE/timings.txt"
}
# settled IDLE: whether the server has seen something for this fault, and
# then nothing for IDLE seconds.
settled() {
  [[ "$(tail -n1 "$OUTAGE/attempts.ndjson" | json 'd["fault"]')" == "$current" ]] &&
    (($(date +%s) - $(stat -c %Y "$OUTAGE/attempts.ndjson") > $1))
}
# settle NAME IDLE [SECONDS]: wait until no client retries any more and a
# fault of SECONDS is over.
settle() {
  local idle="$2"
  ((${3:-0} < idle)) || idle=$(($3 + 1))
  current="$1"
  wait_for "$1 is over" 240 settled "$idle"
}
# The engines' scripts go through these.
# shellcheck disable=SC2034
FAULTS=("none 0" "503 4" "429 4" "refused 4" "503 18" "429 18" "refused 18")
report() {
  python3 -I "$TOKENS/outage-report.py" "$OUTAGE/attempts.ndjson" "$OUTAGE/timings.txt" "$TOKENS/outage.txt" "$1" |
    tee "$OUTAGE/$1.txt" || failed+=("$1")
}
failed=()

for sender in ${OUTAGE_ENGINES:-spark flink airflow}; do
  log "outages, $sender"
  # shellcheck source=/dev/null
  . "$TOKENS/outage-$sender.sh"
  report "$sender"
done
dc rm -sf outage >/dev/null 2>&1 || die "stopping the failing server"
((${#failed[@]} == 0)) || die "${failed[*]}: the outcomes are not those of outage.txt"
