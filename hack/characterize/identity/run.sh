#!/usr/bin/env bash
# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Records what Keycloak answers when a client that authenticates with a
# Kubernetes ServiceAccount token exchanges a person's token for one per
# audience. Keycloak runs in a kind cluster of its own, whose kubeconfig
# stays in .run. The answers go into internal/fixtures/identity; a run
# that fails writes nothing there.
#
#   hack/characterize/identity/run.sh [--keep]
#
# --keep leaves the cluster running.
set -euo pipefail

IDENTITY="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
HERE="$(cd "$IDENTITY/.." && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
RUN="$HERE/.run"
# shellcheck source=../lib.sh
. "$HERE/lib.sh"
# shellcheck source=pins.env
. "$IDENTITY/pins.env"

CLUSTER=saravus-identity
NODE="$CLUSTER-control-plane"
ISSUER=http://127.0.0.1:18180/realms/people

keep=0
case "${1:-}" in
  "") ;;
  --keep) keep=1 ;;
  *) die "unknown argument $1" ;;
esac

mkdir -p "$RUN"
kind() { mise exec "kind@$KIND_VERSION" -- kind "$@"; }
kc() { docker exec -i "$NODE" kubectl --kubeconfig=/etc/kubernetes/admin.conf "$@"; }
cleanup() {
  if ((keep)); then
    log "cluster left running (--keep); delete it with: kind delete cluster --name $CLUSTER"
  else
    kind delete cluster --name "$CLUSTER" --kubeconfig "$RUN/identity.kubeconfig" >/dev/null 2>&1 || true
  fi
}
if kind get clusters 2>/dev/null | grep -qx "$CLUSTER"; then
  die "the cluster $CLUSTER exists already; delete it first"
fi
trap cleanup EXIT

log "the cluster"
kind create cluster --name "$CLUSTER" --image "$KIND_NODE_IMAGE" --config "$IDENTITY/kind.yaml" \
  --kubeconfig "$RUN/identity.kubeconfig" > "$RUN/identity-kind.log" 2>&1 || die "creating the cluster (see $RUN/identity-kind.log)"
kc create configmap realm --from-file=realm.json=/dev/stdin < "$IDENTITY/realm.json" >&2
sed "s|image: KEYCLOAK_IMAGE|image: $KEYCLOAK_IMAGE|" "$IDENTITY/keycloak.yaml" | kc apply -f - >&2
kc rollout status deployment/keycloak --timeout=600s >&2 || die "Keycloak is not ready"
wait_for "the realm answers" 60 curl -fsS "$ISSUER/.well-known/openid-configuration"

out="$RUN/identity"
command rm -rf "$out"
mkdir -p "$out/http"
cd "$ROOT" || die "entering $ROOT"
go run ./hack/characterize/identity -issuer "$ISSUER" -node "$NODE" -out "$out/http" || die "asking Keycloak"
kc logs deployment/keycloak > "$RUN/identity-keycloak.log"

user="$(id -un)"
needles=(-needle "$HOME" -needle "$ROOT" -needle "$(uname -n)" -needle "$(uname -r)")
((${#user} < 3)) || needles+=(-needle "$user")
platform="$(uname -s | tr '[:upper:]' '[:lower:]')/$(uname -m), Docker $(docker version --format '{{.Server.Version}}')"
go run ./hack/characterize/manifest write -dir "$out" -events=false -pins "$IDENTITY/pins.env" -platform "$platform" -date "$(date -u +%F)" ||
  die "writing the manifest"
go run ./hack/characterize/manifest scrub -dir "$out" "${needles[@]}" || die "the answers hold values from this workstation"

dest="$ROOT/internal/fixtures/identity"
mkdir -p "$dest"
command rm -rf "$dest/http" "$dest/manifest.json"
command cp -rf "$out/http" "$out/manifest.json" "$dest/"
log "installed $(find "$dest/http" -name '*.json' | wc -l) answers"
