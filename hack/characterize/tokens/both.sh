# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# Each engine sends to saravus and to another server through the composite
# transport, while one of them fails for 18 seconds from its first request.
# What reaches each must be what both.txt says, with a token for saravus
# and none for the other.
OUTAGE="$OUT/both"
# shellcheck source=timings.sh
. "$TOKENS/timings.sh"
mkdir -p "$OUTAGE"/{saravus,other}
: > "$OUTAGE/saravus/attempts.ndjson"
: > "$OUTAGE/other/attempts.ndjson"
: > "$OUTAGE/timings.txt"
compose+=(-f "$TOKENS/both.yaml")
token both-token
dc up -d to-saravus to-other > "$OUT/up-both.log" 2>&1 || die "starting the failing servers (see $OUT/up-both.log)"

# arm SIDE NAME KIND: have SIDE fail from its next request on.
arm() {
  printf '%s %s 18\n' "$2" "$3" > "$OUTAGE/$1/fault.part"
  command mv -f "$OUTAGE/$1/fault.part" "$OUTAGE/$1/fault"
  until [[ "$(cat "$OUTAGE/$1/armed" 2>/dev/null)" == "$2" ]]; do sleep 0.1; done
}
# fault NAME CASE: have the destination that CASE names fail, and the other
# accept.
fault() {
  local side kind=none
  for side in saravus other; do
    kind=none
    [[ "$2" != "$side"-* ]] || kind="${2#*-}"
    arm "$side" "$1" "$kind"
  done
}
# settled IDLE: whether a server has seen something for this fault, and
# then neither has for IDLE seconds.
settled() {
  local side seen=1
  for side in saravus other; do
    (($(date +%s) - $(stat -c %Y "$OUTAGE/$side/attempts.ndjson") > $1)) || return 1
    [[ "$(tail -n1 "$OUTAGE/$side/attempts.ndjson" | json 'd["fault"]')" != "$current" ]] || seen=0
  done
  return "$seen"
}
# settle NAME IDLE: wait until no client retries any more and the fault,
# which starts at the first request, is over.
settle() {
  current="$1"
  wait_for "$1 is over" 300 settled "$(($2 > 19 ? $2 : 19))"
}
# The engines' scripts go through these.
# shellcheck disable=SC2034
CASES=(none saravus-{503,refused,hang,slow} other-{503,refused,hang,slow})
failed=()
for sender in ${OUTAGE_ENGINES:-spark flink airflow}; do
  log "two destinations, $sender"
  # shellcheck source=/dev/null
  . "$TOKENS/both-$sender.sh"
  python3 -I "$TOKENS/both-report.py" "$OUTAGE" "$TOKENS/both.txt" "$sender" | tee "$OUTAGE/$sender.txt" || failed+=("$sender")
done
dc rm -sf to-saravus to-other >/dev/null 2>&1 || die "stopping the failing servers"
((${#failed[@]} == 0)) || die "${failed[*]}: the outcomes are not those of both.txt"
