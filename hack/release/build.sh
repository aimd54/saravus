#!/usr/bin/env bash
# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Builds and checks everything a release holds, and publishes nothing:
# build.sh snapshot, or build.sh TAG on the commit that TAG names. The result
# goes to hack/release/.run: files/, which people download, and image.tar,
# the image for both platforms.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
RUN="$HERE/.run"
FILES="$RUN/files"
# shellcheck source=pins.env disable=SC1091
. "$HERE/pins.env"
log() { printf 'release: %s\n' "$*" >&2; }
die() { log "FAILED: $*"; exit 1; }

cd "$ROOT"
commit="$(git rev-parse HEAD)"
goreleaser=(release --clean --skip=publish --skip=announce)
case "${1:?usage: build.sh snapshot|TAG}" in
  snapshot)
    version="0.0.0-snapshot.g$(git rev-parse --short HEAD)"
    goreleaser+=(--snapshot)
    ;;
  v*)
    version="${1#v}"
    [[ "$(git rev-parse --verify --end-of-options "refs/tags/$1^{commit}")" == "$commit" ]] || die "the tag does not name this commit"
    export GORELEASER_CURRENT_TAG="$1"
    ;;
  *) die "neither snapshot nor a tag" ;;
esac
export RELEASE_VERSION="$version"
RELEASE_COMMIT="$(git describe --always --dirty --exclude='*')"
export RELEASE_COMMIT
date="$(TZ=UTC git log -1 --format=%cd --date=format-local:%Y-%m-%dT%H:%M:%SZ)"
# Every binary comes from the toolchain that the Dockerfile names.
go="$(sed -nE 's/^FROM .*golang:([0-9.]+)-alpine@.*/\1/p' Dockerfile)"
[[ -n "$go" ]] || die "the Dockerfile names no Go version"
export GOTOOLCHAIN="go$go"

builder=saravus-release-$$
registry=saravus-release-registry-$$
cleanup() {
  docker buildx rm "$builder" >/dev/null 2>&1 || true
  docker rm -f -v "$registry" >/dev/null 2>&1 || true
}
trap cleanup EXIT
command rm -rf "$FILES" "$RUN/image.tar" "$RUN/try"
mkdir -p "$FILES" "$RUN/bin" "$RUN/try"

log "$version: the token providers"
senders/check.sh >&2
command cp -f senders/build/dist/* "$FILES/"

log "the chart"
OUT="$FILES" hack/chart/helm.sh package charts/saravus --version "$version" --app-version "$version" -d /out >&2

log "the image"
docker buildx create --name "$builder" --driver docker-container --driver-opt "image=$BUILDKIT_IMAGE" >/dev/null
make image-archive BUILDER="$builder" IMAGE_ARCHIVE="$RUN/image.tar" VERSION="$version" DATE="$date"

log "the bills of materials"
for arch in amd64 arm64; do
  docker run --rm --network none -v "$RUN/image.tar:/image.tar:ro" "$SYFT_IMAGE" scan "oci-archive:/image.tar" -q \
    --platform "linux/$arch" --source-name saravus --source-version "$version" -o spdx-json >"$FILES/saravus-image_${version}_linux_$arch.spdx.json"
  for package in stdlib github.com/jackc/pgx/v5 base-files; do
    grep -q "\"name\":\"$package\"" "$FILES/saravus-image_${version}_linux_$arch.spdx.json" || die "the image's bill for $arch lacks $package"
  done
done
# Every package that the build says it bundled, at its version, must be in
# the interface's bill.
make web
interface="$FILES/saravus-interface_$version.spdx.json"
docker run --rm --network none -v "$ROOT/web/package-lock.json:/interface/package-lock.json:ro" "$SYFT_IMAGE" scan dir:/interface -q \
  --source-name saravus-interface --source-version "$version" -o spdx-json >"$interface"
sed -nE 's/^## (.+) - ([0-9][^ ]*) \(.*\)$/\1 \2/p' web/dist/app/licenses.md | sort >"$RUN/try/bundled"
jq -r '.packages[] | .name + " " + .versionInfo' "$interface" | sort >"$RUN/try/listed"
grep -q '^react ' "$RUN/try/bundled" || die "the interface's licence notice names no package"
missing="$(comm -23 "$RUN/try/bundled" "$RUN/try/listed")"
[[ -z "$missing" ]] || die "the interface's bill lacks: $missing"

log "the archives"
GOBIN="$RUN/bin" go install "github.com/goreleaser/goreleaser/v2@$GORELEASER_VERSION"
"$RUN/bin/goreleaser" "${goreleaser[@]}"
command cp -f "dist/saravus_${version}_linux_amd64.tar.gz" "dist/saravus_${version}_linux_arm64.tar.gz" dist/checksums.txt "$FILES/"

log "checking the files"
(cd "$FILES" && sha256sum --strict --quiet -c checksums.txt) || die "checksums.txt does not match the files"
for file in "$FILES"/*; do
  name="$(basename "$file")"
  [[ "$name" == checksums.txt ]] || grep -qF "  $name" "$FILES/checksums.txt" || die "checksums.txt lacks $name"
done
[[ "$(wc -l <"$FILES/checksums.txt")" == 8 ]] || die "checksums.txt names $(wc -l <"$FILES/checksums.txt") files, want 8"
host="$(go env GOHOSTARCH)"
tar -xzf "$FILES/saravus_${version}_linux_$host.tar.gz" -C "$RUN/try"
for file in LICENSE NOTICE LICENSES/Apache-2.0.txt LICENSES/GPL-3.0.txt LICENSES/go-modules.txt; do
  cmp "$RUN/try/$file" "$file" || die "the archive's $file is not the repository's"
done
want="saravus $version (commit $RELEASE_COMMIT, built $date)"
got="$("$RUN/try/saravus" version)"
[[ "$got" == "$want" ]] || die "the archive's binary says '$got', want '$want'"

log "checking how they are pushed"
go test -count=1 -tags release ./hack/release/pushtest >&2

log "checking what a registry would serve"
docker run -d --name "$registry" -p 127.0.0.1::5000 "$REGISTRY_IMAGE" >/dev/null
address="$(docker port "$registry" 5000/tcp | head -n1)"
for _ in $(seq 1 30); do
  if curl -fsS "http://$address/v2/" >/dev/null 2>&1; then break; fi
  sleep 1
done
PLAIN_HTTP=1 "$HERE/push.sh" "$version" "$address/saravus" "$address/charts" >"$RUN/try/pushed"
cat "$RUN/try/pushed" >&2
image="$address/saravus@$(sed -n 's/^image=//p' "$RUN/try/pushed")"
docker pull -q "$image" >/dev/null
hack/check-image.sh "$image" "$version" >&2
docker rmi "$image" >/dev/null
KUBECONFIG_FILE=/dev/null hack/chart/helm.sh template saravus "oci://$address/charts/saravus" --version "$version" --plain-http \
  --set database.existingSecret=a --set config=senders: >"$RUN/try/chart.yaml"
grep -qF "image: \"ghcr.io/aimd54/saravus:$version\"" "$RUN/try/chart.yaml" || die "the chart does not name the image of $version"
if PLAIN_HTTP=1 "$HERE/push.sh" "$version" "$address/saravus" "$address/charts" >/dev/null 2>"$RUN/try/again"; then
  die "a version was pushed twice"
fi
grep -q "exists already" "$RUN/try/again" || die "the second push failed for another reason: $(cat "$RUN/try/again")"
log "$version is in $FILES"
