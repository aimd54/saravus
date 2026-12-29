# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=sh
#
# Runs in the engine's pod: flow.sh WRITER URL sends one event after the
# other, each over a connection of its own and once only, until /tmp/stop
# exists. It writes one line per event to /tmp/flow.WRITER: its number and
# the answer, or curl's error and how far the request went.
#
# The name in URL is looked up before the event is sent. A lookup that no DNS
# server answered is made once more, and written to /tmp/lookups.WRITER. An
# answer that the name does not exist is final.
writer="$1"
url="$2"
host="${url#*://}"
host="${host%%/*}"
n=0
format=' %{http_code}%{onerror} connected=%{time_connect} uploaded=%{size_upload} total=%{time_total} to=%{remote_ip}'
: >"/tmp/flow.$writer"
: >"/tmp/lookups.$writer"
# lookup: the name's address, or nothing. The resolver asks twice in 5 seconds.
lookup() { getent ahostsv4 "$host" | awk 'NR == 1 { print $1 }'; }
while [ ! -e /tmp/stop ]; do
  n=$((n + 1))
  start="$(date +%s)"
  address="$(lookup)"
  waited=$(($(date +%s) - start))
  # An answer that the name does not exist comes well within 4 seconds.
  if [ -z "$address" ] && [ "$waited" -ge 4 ]; then
    echo "event $n: no DNS answer for $host in $waited s, asked once more" >>"/tmp/lookups.$writer"
    address="$(lookup)"
  fi
  if [ -z "$address" ]; then
    echo "$n not sent: $host has no address" >>"/tmp/flow.$writer"
    continue
  fi
  id="$(printf '%08d-0000-4000-8000-%012d' "$writer" "$n")"
  answer="$(curl -sS --resolve "$host:80:$address" --connect-timeout 5 -m 30 -w "$format" -H "Authorization: Bearer $(cat /var/run/secrets/saravus/token)" -H 'Content-Type: application/json' -d @- "$url" 2>&1 <<EVENT
{"eventTime":"$(date -u +%Y-%m-%dT%H:%M:%SZ)","producer":"https://github.com/aimd54/saravus/tree/main/hack/chart","schemaURL":"https://openlineage.io/spec/2-0-2/OpenLineage.json#/\$defs/RunEvent","eventType":"COMPLETE","run":{"runId":"$id"},"job":{"namespace":"team-sales","name":"flow"},"inputs":[{"namespace":"iceberg://lakehouse","name":"lake.raw.orders"}],"outputs":[{"namespace":"iceberg://lakehouse","name":"lake.gold.revenue"}]}
EVENT
)"
  echo "$n $(echo "$answer" | tr -d '\n')" >>"/tmp/flow.$writer"
done
