#!/usr/bin/env bash
# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Pushes what build.sh left in hack/release/.run:
#   push.sh VERSION IMAGE CHARTS
# IMAGE is the image's repository, and CHARTS where the chart's goes. It
# refuses a version that is there already, or a registry that does not say
# whether it is, and prints the digests of the image, of each platform's part
# and of the chart, as NAME=DIGEST. The
# credentials are Docker's, and PLAIN_HTTP is for a registry without TLS.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
RUN="$HERE/.run"
# shellcheck source=pins.env disable=SC1091
. "$HERE/pins.env"
# shellcheck source=../chart/pins.env disable=SC1091
. "$HERE/../chart/pins.env"
version="${1:?usage: push.sh VERSION IMAGE CHARTS}"
image="${2:?usage: push.sh VERSION IMAGE CHARTS}"
charts="${3:?usage: push.sh VERSION IMAGE CHARTS}"
die() { printf 'push: FAILED: %s\n' "$*" >&2; exit 1; }

box=(docker run --rm --network host -v "$RUN:/run/release:ro")
if [[ -f "${DOCKER_CONFIG:-$HOME/.docker}/config.json" && -z "${PLAIN_HTTP:-}" ]]; then
  box+=(-v "${DOCKER_CONFIG:-$HOME/.docker}/config.json:/auth.json:ro" -e REGISTRY_AUTH_FILE=/auth.json -e HELM_REGISTRY_CONFIG=/auth.json)
fi
# Pulled first: docker run would write of it among what the tools say, with a
# digest in the form of helm's.
for tool in "$SKOPEO_IMAGE" "$HELM_IMAGE"; do docker pull --quiet "$tool" >&2 || die "pulling $tool"; done
skopeo() { "${box[@]}" "$SKOPEO_IMAGE" "$@"; }
from=() to=() helm=()
if [[ -n "${PLAIN_HTTP:-}" ]]; then
  from=(--tls-verify=false) to=(--dest-tls-verify=false) helm=(--plain-http)
fi
# The digest of what a reference leads to, read as it is stored, since
# skopeo reads nothing else of a chart.
stored() { skopeo inspect "${from[@]}" --raw "docker://$1" >"$RUN/stored.json" && digest_of "$RUN/stored.json"; }
digest_of() { printf 'sha256:%s\n' "$(sha256sum <"$1" | cut -d' ' -f1)"; }

# absent REFERENCE: go on only if the registry says that it is not there. Any
# other answer could hide a version that a push would replace.
absent() {
  if skopeo inspect "${from[@]}" --raw "docker://$1" >/dev/null 2>"$RUN/lookup"; then
    die "$1 exists already; a version is pushed once"
  fi
  case "$(cat "$RUN/lookup")" in
    *"reading manifest "*": manifest unknown"*) ;;
    # What some registries say of a package before its first version; ghcr.io
    # says "manifest unknown" to a token that may write packages.
    *"reading manifest "*": name unknown"*) printf 'push: the package of %s does not exist yet\n' "$1" >&2 ;;
    *) die "cannot tell whether $1 exists: $(cat "$RUN/lookup")" ;;
  esac
}
absent "$image:$version"
absent "$charts/saravus:$version"

# The digests to sign are those of the files that were built and checked,
# and the registry has to give the same.
want="$(tar -xOf "$RUN/image.tar" index.json | jq -er '.manifests | if length == 1 then .[0].digest else error("not one image") end')"
tar -xOf "$RUN/image.tar" "blobs/sha256/${want#sha256:}" >"$RUN/index.json"
[[ "$(digest_of "$RUN/index.json")" == "$want" ]] || die "image.tar does not hold $want"
amd64="" arm64=""
for arch in amd64 arm64; do
  printf -v "$arch" '%s' "$(jq -er --arg arch "$arch" '[.manifests[] | select(.platform.architecture == $arch and .platform.os == "linux")] | if length == 1 then .[0].digest else error("not one manifest") end' "$RUN/index.json")"
  [[ "${!arch}" == sha256:* ]] || die "image.tar has no digest for $arch"
done
skopeo copy --quiet --all --preserve-digests "${to[@]}" oci-archive:/run/release/image.tar "docker://$image:$version" >&2
got="$(stored "$image:$version")"
[[ "$got" == "$want" ]] || die "$image:$version is $got, want $want"

# helm makes the chart's manifest as it pushes, and says its digest. The
# manifest has to name the file that was checked.
"${box[@]}" "$HELM_IMAGE" push "${helm[@]}" "/run/release/files/saravus-$version.tgz" "oci://$charts" >"$RUN/helm" 2>&1 || { cat "$RUN/helm" >&2; die "pushing the chart"; }
chart="$(sed -nE 's/^Digest: (sha256:[0-9a-f]{64})$/\1/p' "$RUN/helm")"
[[ "$chart" =~ ^sha256:[0-9a-f]{64}$ ]] || die "helm does not name one digest: $(cat "$RUN/helm")"
got="$(stored "$charts/saravus:$version")"
[[ "$got" == "$chart" ]] || die "$charts/saravus:$version is $got, want $chart"
file="$(digest_of "$RUN/files/saravus-$version.tgz")"
jq -e --arg file "$file" '[.layers[].digest] | index($file) != null' "$RUN/stored.json" >/dev/null || die "the chart that was pushed does not hold $file"

printf 'image=%s\namd64=%s\narm64=%s\nchart=%s\n' "$want" "$amd64" "$arm64" "$chart"
