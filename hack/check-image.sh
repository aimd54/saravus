#!/usr/bin/env bash
# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Checks a built image: check-image.sh IMAGE VERSION. Each container runs
# as the image's own user with a read-only root and no capability.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
image="${1:?usage: check-image.sh IMAGE VERSION}"
version="${2:?usage: check-image.sh IMAGE VERSION}"
die() { printf 'image: FAILED: %s\n' "$*" >&2; exit 1; }

work="$(mktemp -d)"
box=""
cleanup() {
  if [[ -n "$box" ]]; then docker rm -f "$box" >/dev/null 2>&1 || true; fi
  command rm -rf "$work"
}
trap cleanup EXIT

platform="$(docker image inspect -f '{{.Os}}/{{.Architecture}}' "$image")"
confined=(--platform "$platform" --read-only --cap-drop ALL --security-opt no-new-privileges)

# field WANT FORMAT: compare one field of the image's configuration.
field() {
  local got
  got="$(docker image inspect -f "$2" "$image")"
  [[ "$got" == "$1" ]] || die "$2 is '$got', want '$1'"
}
field 65532:65532 '{{.Config.User}}'
field '["/usr/local/bin/saravus"]' '{{json .Config.Entrypoint}}'
field AGPL-3.0-only '{{index .Config.Labels "org.opencontainers.image.licenses"}}'
field "$version" '{{index .Config.Labels "org.opencontainers.image.version"}}'
for label in title description source licenses revision created; do
  [[ -n "$(docker image inspect -f "{{index .Config.Labels \"org.opencontainers.image.$label\"}}" "$image")" ]] || die "the label $label is empty"
done

got="$(docker run --rm "${confined[@]}" "$image" version)" || die "'version' does not run: $got"
[[ "$got" == "saravus $version (commit "* ]] || die "'version' says '$got', want $version"

box="$(docker create "${confined[@]}" "$image" version)"
docker export "$box" | tar -t >"$work/files"
for file in LICENSE NOTICE LICENSES/Apache-2.0.txt LICENSES/GPL-3.0.txt LICENSES/go-modules.txt; do
  docker cp -q "$box:/$file" "$work/licence" || die "there is no /$file"
  cmp "$work/licence" "$HERE/../$file" || die "/$file is not the repository's"
done
docker rm "$box" >/dev/null
box=""
grep -qx 'etc/ssl/certs/ca-certificates.crt' "$work/files" || die "there are no certificate authorities"

# A named time zone must work from the binary's own data. The base image's
# is hidden, and there must be none in another place, or the check would
# pass without the embedded data. The missing database URL is reported
# after the zone is loaded.
elsewhere="$(grep -E '(Europe/Paris|zoneinfo\.zip|lib/time/zip)$' "$work/files" | grep -v '^usr/share/zoneinfo/' || true)"
[[ -z "$elsewhere" ]] || die "zone data that this check does not hide: $elsewhere"
printf 'health:\n  timeZone: Europe/Paris\n' >"$work/zone.yaml"
chmod 755 "$work"
chmod 644 "$work/zone.yaml"
code=0
got="$(timeout 60 docker run --rm "${confined[@]}" --tmpfs /usr/share/zoneinfo \
  -v "$work/zone.yaml:/zone.yaml:ro" "$image" web --config /zone.yaml 2>&1)" || code=$?
[[ "$code" == 1 && "$got" == *"SARAVUS_DATABASE_URL is not set"* ]] ||
  die "with a named time zone and no zone data in the image, exit $code: $got"

# The interface is served, not the page that stands in for it.
box="$(docker run -d "${confined[@]}" -p 127.0.0.1::8080 "$image" demo --addr 0.0.0.0:8080)"
address="$(docker port "$box" 8080/tcp | head -n1)"
curl -fsS --retry 30 --retry-delay 1 --retry-all-errors -o "$work/index.html" "http://$address/" 2>"$work/curl" ||
  { docker logs "$box" >&2; die "the interface is not served: $(tail -n1 "$work/curl")"; }
grep -q '<script type="module"' "$work/index.html" || die "the interface is not in the binary"
curl -fsS -o "$work/licenses.md" "http://$address/licenses.md"
grep -q 'GNU GENERAL PUBLIC LICENSE' "$work/licenses.md" || die "the interface's licences are not served"

echo "image: $image ($platform) passed, $(docker image inspect -f '{{.Size}}' "$image") bytes"
