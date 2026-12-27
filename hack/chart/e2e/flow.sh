# Copyright The saravus Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=sh
#
# Runs in the engine's pod: flow.sh WRITER URL sends one event after the
# other, each over a connection of its own and once only, until /tmp/stop
# exists. It writes one line per event to /tmp/flow.WRITER: its number and
# the answer, or curl's error and how far the request went.
writer="$1"
url="$2"
n=0
format=' %{http_code}%{onerror} resolved=%{time_namelookup} connected=%{time_connect} uploaded=%{size_upload} total=%{time_total} to=%{remote_ip}'
: >"/tmp/flow.$writer"
while [ ! -e /tmp/stop ]; do
  n=$((n + 1))
  id="$(printf '%08d-0000-4000-8000-%012d' "$writer" "$n")"
  answer="$(curl -sS --connect-timeout 5 -m 30 -w "$format" -H "Authorization: Bearer $(cat /var/run/secrets/saravus/token)" -H 'Content-Type: application/json' -d @- "$url" 2>&1 <<EVENT
{"eventTime":"$(date -u +%Y-%m-%dT%H:%M:%SZ)","producer":"https://github.com/aimd54/saravus/tree/main/hack/chart","schemaURL":"https://openlineage.io/spec/2-0-2/OpenLineage.json#/\$defs/RunEvent","eventType":"COMPLETE","run":{"runId":"$id"},"job":{"namespace":"team-sales","name":"flow"},"inputs":[{"namespace":"iceberg://lakehouse","name":"lake.raw.orders"}],"outputs":[{"namespace":"iceberg://lakehouse","name":"lake.gold.revenue"}]}
EVENT
)"
  echo "$n $(echo "$answer" | tr -d '\n')" >>"/tmp/flow.$writer"
done
