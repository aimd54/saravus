#!/usr/bin/env bash
# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Installs the chart in a kind cluster of its own, beside Postgres, in a
# namespace that enforces the restricted pod security profile, and checks
# what only a cluster can show: an event sent with a ServiceAccount's token,
# its journey, an upgrade from the release before while events flow, a lost DNS
# packet while intake starts, lost DNS packets of the sender, the network
# policies, and an outage of Postgres. The cluster's kubeconfig stays in
# hack/chart/.run, and the cluster is deleted at the end.
#
#   hack/chart/e2e/run.sh [--keep]
#
# --keep leaves the cluster running. IMAGE names the image to install.
set -euo pipefail

E2E="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
HERE="$(cd "$E2E/.." && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
RUN="$HERE/.run/e2e"
# shellcheck source=../pins.env disable=SC1091
. "$HERE/pins.env"
: "${IMAGE:?IMAGE is not set}" "${POSTGRES_IMAGE:?POSTGRES_IMAGE is not set}"
CLUSTER=saravus-chart-e2e
INTAKE=http://saravus-intake.saravus.svc
WEB=http://saravus-web.saravus.svc
# Seconds to wait for an event's answer: longer than flow.sh gives two lookups
# and curl, so that curl's error is written.
ANSWERED=45
export KUBECONFIG="$RUN/kubeconfig"

log() { printf 'chart-e2e: %s\n' "$*" >&2; }
die() { log "FAILED: $*"; exit 1; }
keep=0
case "${1:-}" in
  "") ;;
  --keep) keep=1 ;;
  *) die "unknown argument $1" ;;
esac

command rm -rf "$RUN"
mkdir -p "$RUN" "$HERE/.run/bin"
GOBIN="$HERE/.run/bin" go install "sigs.k8s.io/kind@$KIND_VERSION"
kind() { "$HERE/.run/bin/kind" "$@"; }
kc() { docker exec -i "$CLUSTER-control-plane" kubectl --kubeconfig=/etc/kubernetes/admin.conf "$@"; }
helm() { KUBECONFIG_FILE="$KUBECONFIG" "$HERE/helm.sh" "$@"; }

cleanup() {
  local code=$?
  if ((code)); then
    for what in "-n saravus describe pods" "get pods -A -o wide" "-n saravus logs --prefix --tail=50 -l app.kubernetes.io/name=saravus" "-n kube-system logs --prefix --tail=20 -l app=kindnet"; do
      # shellcheck disable=SC2086
      kc $what >>"$RUN/state.log" 2>&1 || true
    done
    sender >>"$RUN/state.log" 2>&1 || true
    tail -n 300 "$RUN/state.log" >&2 || true
  fi
  if ((keep)); then
    log "cluster left running (--keep); delete it with: $HERE/.run/bin/kind delete cluster --name $CLUSTER"
  else
    kind delete cluster --name "$CLUSTER" >/dev/null 2>&1 || true
  fi
}
if kind get clusters 2>/dev/null | grep -qx "$CLUSTER"; then
  die "the cluster $CLUSTER exists already; delete it first"
fi
trap cleanup EXIT

# until_true WHAT SECONDS CMD...: run CMD every second until it succeeds.
until_true() {
  local what="$1" deadline=$((SECONDS + $2))
  shift 2
  until "$@" >/dev/null 2>&1; do
    ((SECONDS < deadline)) || die "$what: not reached"
    sleep 1
  done
}
# client NAMESPACE CMD...: run CMD in the pod of that namespace. It has no
# stdin: kubectl exec can lose what it is given there and exit 0.
client() {
  local pod=client
  if [[ "$1" == team-sales ]]; then pod=engine; fi
  kc -n "$1" exec "$pod" -- "${@:2}"
}
# sender: what the engine's pod sent, what it is doing, and what is recorded.
sender() {
  echo "== the engine's pod"
  # shellcheck disable=SC2016
  client team-sales sh -c 'for f in /tmp/flow.[0-9]; do echo "$f: $(wc -l <"$f") lines"; head -n 3 "$f"; echo ...; tail -n 3 "$f"; done; tail -n 5 /tmp/lookups.*; ps; netstat -tn | head -n 20' || true
  echo "== events recorded: $(sql "SELECT count(*) FROM raw_events")"
}
# status NAMESPACE URL: the status that a pod there gets, 000 without an
# answer.
status() { client "$1" curl -s -o /dev/null --connect-timeout 5 -m 15 -w '%{http_code}' "$2" || true; }
# expect WHAT WANT NAMESPACE URL
expect() {
  local got
  got="$(status "$3" "$4")"
  [[ "$got" == "$2" ]] || die "$1: the answer is $got, want $2"
  log "$1: $got"
}
# allowed WHAT NAMESPACE URL: a node can apply a policy, or route to a new pod,
# a moment after the pod is ready.
allowed() {
  answers() { [[ "$(status "$1" "$2")" == 200 ]]; }
  until_true "$1" 30 answers "$2" "$3"
  log "$1: 200"
}
sql() { kc -n postgres exec deployment/postgres -- psql -qtAX -v ON_ERROR_STOP=1 -U postgres -d saravus -c "$1"; }
pods() { kc -n saravus get pods -l "app.kubernetes.io/component=$1" --field-selector=status.phase=Running -o jsonpath="$2"; }
settings=(-f hack/chart/values/e2e.yaml --set image.tag=one)
upgrade() { helm upgrade --install saravus charts/saravus -n saravus "${settings[@]}" --wait --timeout 5m "$@" >"$RUN/helm.log" 2>&1 || { cat "$RUN/helm.log" >&2; die "helm upgrade"; }; }

log "the cluster"
kind create cluster --name "$CLUSTER" --image "$KIND_NODE_IMAGE" --config "$E2E/kind.yaml" >"$RUN/kind.log" 2>&1 ||
  { cat "$RUN/kind.log" >&2; die "creating the cluster"; }
# The release before, for this platform alone, and the image to test.
printf 'FROM %s\n' "$RELEASE_BEFORE" | docker build -q -t saravus-chart:one - >/dev/null || die "pulling $RELEASE_BEFORE"
docker tag "$IMAGE" saravus-chart:two
kind load docker-image --name "$CLUSTER" saravus-chart:one saravus-chart:two >>"$RUN/kind.log" 2>&1 || die "loading the images"

for ns in saravus postgres team-sales gateway monitoring stranger; do kc create namespace "$ns" >/dev/null; done
kc label namespace saravus pod-security.kubernetes.io/enforce=restricted >/dev/null
if out="$(kc -n saravus run refused --image=saravus-chart:one --privileged --dry-run=server 2>&1)" || [[ "$out" != *PodSecurity* ]]; then
  die "the namespace accepts a privileged pod: $out"
fi

log "Postgres, behind a private authority"
(
  cd "$RUN"
  openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj "/CN=chart-e2e" -keyout ca.key -out ca.crt
  openssl req -newkey rsa:2048 -nodes -subj "/CN=postgres" -keyout tls.key -out tls.csr
  printf 'subjectAltName=DNS:postgres.postgres.svc\n' >san
  openssl x509 -req -in tls.csr -CA ca.crt -CAkey ca.key -CAcreateserial -days 2 -extfile san -out tls.crt
) >"$RUN/openssl.log" 2>&1
password="$(openssl rand -hex 24)"
kc create -f - >/dev/null <<EOF
apiVersion: v1
kind: Secret
metadata: {name: postgres, namespace: postgres}
stringData: {password: $password}
---
apiVersion: v1
kind: Secret
metadata: {name: postgres-tls, namespace: postgres}
data: {tls.crt: $(base64 -w0 <"$RUN/tls.crt"), tls.key: $(base64 -w0 <"$RUN/tls.key")}
---
apiVersion: v1
kind: Secret
metadata: {name: saravus-database, namespace: saravus}
stringData: {url: "postgres://postgres:$password@postgres.postgres.svc:5432/saravus?sslmode=verify-full"}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: internal-ca, namespace: saravus}
data:
  ca.crt: |
$(sed 's/^/    /' "$RUN/ca.crt")
EOF
sed -e "s|POSTGRES_IMAGE|$POSTGRES_IMAGE|" -e "s|CURL_IMAGE|$CURL_IMAGE|" "$E2E/cluster.yaml" | kc create -f - >/dev/null
kc -n postgres rollout status deployment/postgres --timeout=300s >/dev/null || die "Postgres is not ready"
for ns in gateway monitoring stranger; do kc -n "$ns" wait --for=condition=Ready pod/client --timeout=180s >/dev/null; done
kc -n team-sales wait --for=condition=Ready pod/engine --timeout=180s >/dev/null

log "the chart"
upgrade
cat "$RUN/helm.log" >&2
nodes="$(pods intake '{range .items[*]}{.spec.nodeName}{"\n"}{end}' | sort -u | wc -l)"
[[ "$nodes" == 2 ]] || die "intake's two pods are on $nodes nodes"

log "one event, with the token of a ServiceAccount"
# shellcheck disable=SC2016
client team-sales sh -c 'printf "%s\n" "$1" >/tmp/flow.sh' sh "$(cat "$E2E/flow.sh")"
# unsigned URL: the answer to an event without a token.
unsigned() { client team-sales curl -s -o /dev/null --connect-timeout 2 -m 5 -w '%{http_code}' -H 'Content-Type: application/json' -d '{}' "$1/api/v1/lineage"; }
# A pod is ready a moment before each node lets connections through to it.
# The Service is asked last, and its answer is kept in answer.
reached() {
  local url
  for url in $(pods intake '{range .items[*]}http://{.status.podIP}:8081{"\n"}{end}') "$INTAKE"; do
    answer="$(unsigned "$url")"
    [[ "$answer" =~ ^[1-5] ]] || return 1
  done
}
until_true "intake's pods and Service" 60 reached
[[ "$answer" == 401 ]] || die "without a token: the answer is $answer, want 401"
# kindnet can lose the first packet of a connection while it rewrites its
# rules, for a few seconds after a pod changes. Events are sent once only here,
# so one whose packet is lost is lost too.
rewrites() { kc -n kube-system logs -l app=kindnet --tail=-1 "$@"; }
settled() {
  rewrites >"$RUN/kindnet" && grep -q 'Syncing nftables rules' "$RUN/kindnet" || return 1
  rewrites --since=4s >"$RUN/kindnet" && ! grep -q 'Syncing nftables rules' "$RUN/kindnet"
}
until_true "the network's rules at rest" 60 settled
# flow WRITER: send events until /tmp/stop exists.
flow() { client team-sales sh -c "rm -f /tmp/stop; sh /tmp/flow.sh $1 $INTAKE/api/v1/lineage"; }
# lookups WRITER...: print the lookups that flow.sh made once more.
lookups() {
  local writer line
  for writer; do
    client team-sales cat "/tmp/lookups.$writer" >"$RUN/lookups.$writer"
    while read -r line; do log "writer $writer, $line"; done <"$RUN/lookups.$writer"
  done
}
flow 0 &
until_true "an answer" "$ANSWERED" client team-sales test -s /tmp/flow.0
client team-sales touch /tmp/stop
wait $!
lookups 0
client team-sales cat /tmp/flow.0 >"$RUN/flow.0"
[[ "$(head -n1 "$RUN/flow.0")" == '1 {"status":"stored"} 200' ]] || die "the first event: $(head -n1 "$RUN/flow.0")"

log "its journey"
summary() { client gateway curl -sf "$WEB/api/v1/journeys" >"$RUN/journeys.json" && grep -q '"name":"lake.gold.revenue"' "$RUN/journeys.json"; }
until_true "the table in the list" 30 summary
id="$(grep -oE '"id":"d-[^"]+"' "$RUN/journeys.json" | head -n1 | cut -d'"' -f4)"
client gateway curl -sf "$WEB/api/v1/journeys/$id" >"$RUN/journey.json" || die "the journey of $id"
for hop in lake.gold.revenue flow lake.raw.orders; do
  grep -q "\"name\":\"$hop\"" "$RUN/journey.json" || die "the journey lacks $hop: $(cat "$RUN/journey.json")"
done
client gateway curl -sf "$WEB/" | grep -q '<script type="module"' || die "the interface is not served"

log "an upgrade while events flow"
for role in intake web; do pods "$role" '{range .items[*]}{.metadata.name}{"\n"}{end}'; done >"$RUN/before"
flow 1 & one=$!
flow 2 & two=$!
until_true "events" "$ANSWERED" client team-sales sh -c 'test -s /tmp/flow.1 && test -s /tmp/flow.2'
sent() { client team-sales sh -c 'cat /tmp/flow.1 /tmp/flow.2' | wc -l; }
start="$(sent)"
# A new image and a new configuration.
{
  kc -n saravus get configmap saravus -o jsonpath='{.data.saravus\.yaml}'
  echo '# Changed.'
} >"$RUN/saravus.yaml"
settings+=(--set image.tag=two --set-file "config=${RUN#"$ROOT/"}/saravus.yaml")
upgrade
old_gone() { kc -n saravus get pods -o name >"$RUN/after" && grep -q intake "$RUN/after" && grep -q web "$RUN/after" && ! grep -qFf "$RUN/before" "$RUN/after"; }
until_true "the old pods gone" 60 old_gone
end="$(sent)"
client team-sales touch /tmp/stop
wait "$one" "$two"
lookups 1 2
pods intake '{range .items[*]}{.spec.containers[0].image}{"\n"}{end}' | sort -u >"$RUN/images"
[[ "$(cat "$RUN/images")" == saravus-chart:two ]] || die "after the upgrade intake runs $(cat "$RUN/images")"
((end - start > 100)) || die "only $((end - start)) events were sent during the upgrade, too few to tell"
client team-sales sh -c 'cat /tmp/flow.1 /tmp/flow.2' >"$RUN/flow"
lost="$(grep -cvE '^[0-9]+ \{"status":"stored"\} 200$' "$RUN/flow" || true)"
[[ "$lost" == 0 ]] || { grep -m 10 -vE '\} 200$' "$RUN/flow" >&2; die "$lost of $(wc -l <"$RUN/flow") events were not stored at the first try"; }
recorded="$(sql "SELECT count(*) FROM raw_events WHERE convert_from(raw, 'UTF8') ~ '\"runId\":\"0000000[12]-'")"
[[ "$recorded" == "$(wc -l <"$RUN/flow")" ]] || die "$recorded events are recorded of $(wc -l <"$RUN/flow") sent"
log "$((end - start)) events sent during the upgrade, all $recorded recorded"
schema() { sql "SELECT count(*) FROM schema_migrations"; }
[[ "$(schema)" == "$(find internal/store/postgres/migrations -name '*.sql' | wc -l)" ]] || die "the database is at migration $(schema)"

log "a lost DNS packet while intake starts"
# Each node drops the first query it sees for a name that begins with the
# label "kubernetes", as the issuer's does, and no other packet.
mapfile -t node_names < <(kind get nodes --name "$CLUSTER")
for node in "${node_names[@]}"; do
  docker exec -i "$node" nft -f - <<'EOF' || die "the rule that drops a query on $node"
table inet lost {
  chain first {
    type filter hook prerouting priority raw;
    udp dport 53 @th,160,88 0x0a6b756265726e65746573 limit rate 1/day burst 1 packets counter drop
  }
}
EOF
done
flow 4 & four=$!
until_true "events" "$ANSWERED" client team-sales test -s /tmp/flow.4
kc -n saravus rollout restart deployment/saravus-intake >/dev/null
kc -n saravus rollout status deployment/saravus-intake --timeout=180s >/dev/null || die "intake is not ready after a lost query"
# Events go on for longer than a failure would last.
sleep 10
client team-sales touch /tmp/stop
wait "$four"
dropped=0
for node in "${node_names[@]}"; do
  n="$(docker exec "$node" nft list table inet lost | grep -oE 'counter packets [0-9]+' | cut -d' ' -f3)"
  dropped=$((dropped + n))
  docker exec "$node" nft delete table inet lost
done
((dropped > 0)) || die "no query was dropped, so nothing was tested"
lookups 4
client team-sales cat /tmp/flow.4 >"$RUN/flow.4"
lost="$(grep -cvE '^[0-9]+ \{"status":"stored"\} 200$' "$RUN/flow.4" || true)"
[[ "$lost" == 0 ]] || { grep -m 10 -vE '\} 200$' "$RUN/flow.4" >&2; die "$lost of $(wc -l <"$RUN/flow.4") events were not stored at the first try after $dropped lost queries"; }
log "$dropped queries dropped, all $(wc -l <"$RUN/flow.4") events stored"

log "lost DNS packets of the sender"
# The engine's node drops the pod's first query and the resolver's second try.
engine() { kc -n team-sales get pod engine -o jsonpath="$1"; }
node="$(engine '{.spec.nodeName}')"
docker exec -i "$node" nft -f - <<EOF || die "the rule that drops the sender's queries on $node"
table inet lost {
  chain first {
    type filter hook prerouting priority raw;
    ip saddr $(engine '{.status.podIP}') udp dport 53 limit rate 1/day burst 2 packets counter drop
  }
}
EOF
flow 5 &
until_true "events" "$ANSWERED" client team-sales test -s /tmp/flow.5
client team-sales touch /tmp/stop
wait $!
dropped="$(docker exec "$node" nft list table inet lost | grep -oE 'counter packets [0-9]+' | cut -d' ' -f3)"
docker exec "$node" nft delete table inet lost
[[ "$dropped" == 2 ]] || die "$dropped of the sender's queries were dropped, want 2"
lookups 5
grep -q '^event 1: no DNS answer' "$RUN/lookups.5" || die "the sender did not write that it asked once more"
client team-sales cat /tmp/flow.5 >"$RUN/flow.5"
lost="$(grep -cvE '^[0-9]+ \{"status":"stored"\} 200$' "$RUN/flow.5" || true)"
[[ "$lost" == 0 ]] || { grep -m 10 -vE '\} 200$' "$RUN/flow.5" >&2; die "$lost of $(wc -l <"$RUN/flow.5") events were not stored after the sender's lost queries"; }
recorded="$(sql "SELECT count(*) FROM raw_events WHERE convert_from(raw, 'UTF8') ~ '\"runId\":\"00000005-'")"
[[ "$recorded" == "$(wc -l <"$RUN/flow.5")" ]] || die "$recorded events are recorded of $(wc -l <"$RUN/flow.5") sent"
log "$dropped queries dropped, all $recorded events recorded"

log "the network policies"
intake_pod="$(pods intake '{.items[0].status.podIP}')"
web_pod="$(pods web '{.items[0].status.podIP}')"
allowed "a sender's namespace to intake" team-sales "$INTAKE/healthz"
allowed "the gateway's namespace to web" gateway "$WEB/healthz"
allowed "Prometheus' namespace to intake's metrics" monitoring "http://$intake_pod:9091/metrics"
allowed "Prometheus' namespace to web's metrics" monitoring "http://$web_pod:9091/metrics"
# refused STATUS: what the namespaces that are not allowed get.
refused() {
  expect "another namespace to intake" "$1" stranger "$INTAKE/healthz"
  expect "another namespace to web" "$1" stranger "$WEB/healthz"
  expect "another namespace to metrics" "$1" stranger "http://$intake_pod:9091/metrics"
  expect "a sender's namespace to web" "$1" team-sales "$WEB/healthz"
  expect "a sender's namespace to metrics" "$1" team-sales "http://$intake_pod:9091/metrics"
  expect "Prometheus' namespace to intake" "$1" monitoring "$INTAKE/healthz"
}
refused 000
# The same requests pass without the policies, so it is they that refuse,
# and the cluster's network enforces them.
upgrade --set networkPolicy.enabled=false
answered() { [[ "$(status stranger "http://$intake_pod:9091/metrics")" == "$1" ]]; }
until_true "the policies gone" 30 answered 200
refused 200
upgrade
until_true "the policies again" 30 answered 000
refused 000

log "secrets"
[[ "$(kc -n saravus get secret saravus-database -o jsonpath='{.data.url}' | base64 -d)" == *"$password"* ]] || die "the Secret does not hold the password"
{
  helm get manifest saravus -n saravus
  helm get values saravus -n saravus --all
  kc -n saravus get configmaps,deployments,replicasets,pods -o yaml
  kc -n saravus logs --tail=-1 --prefix -l app.kubernetes.io/name=saravus
} >"$RUN/shown" 2>&1
grep -q 'name: saravus-database' "$RUN/shown" || die "what was read of the release does not name its Secret"
if grep -qF "$password" "$RUN/shown"; then die "the database's password is outside its Secret"; fi

log "an outage of Postgres"
kc -n postgres scale deployment/postgres --replicas=0 >/dev/null
postgres_gone() { kc -n postgres get pods -o name >"$RUN/postgres" && [[ ! -s "$RUN/postgres" ]]; }
until_true "Postgres gone" 60 postgres_gone
kc -n saravus rollout restart deployment/saravus-intake >/dev/null
sleep 25
# shellcheck disable=SC2016
answer="$(client team-sales sh -c 'curl -s -m 30 -D - -o /dev/null -H "Authorization: Bearer $(cat /var/run/secrets/saravus/token)" -H "Content-Type: application/json" -d "$1" "$2"' sh \
  '{"eventTime":"2026-12-25T00:00:00Z","producer":"https://github.com/aimd54/saravus","schemaURL":"https://openlineage.io/spec/2-0-2/OpenLineage.json#/$defs/RunEvent","eventType":"COMPLETE","run":{"runId":"00000003-0000-4000-8000-000000000001"},"job":{"namespace":"team-sales","name":"outage"}}' "$INTAKE/api/v1/lineage")"
[[ "$answer" == *" 503 "* && "$answer" == *Retry-After:* ]] || die "an event during the outage: $answer"
expect "web during the outage" 200 gateway "$WEB/api/v1/journeys"
ready="$(kc -n saravus get pods -l app.kubernetes.io/component=intake -o jsonpath='{range .items[*]}{.status.containerStatuses[0].ready} {.status.containerStatuses[0].restartCount}{"\n"}{end}' | sort)"
# The two pods that had started stay ready, and the new one waits.
[[ "$ready" == $'false 0\ntrue 0\ntrue 0' ]] || die "intake's pods, ready and restarts: $ready"
log "passed"
