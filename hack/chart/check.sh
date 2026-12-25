#!/usr/bin/env bash
# Copyright The saravus Authors
# SPDX-License-Identifier: Apache-2.0
#
# Checks charts/saravus: helm lint, the tests that read what it renders, and
# the schemas of the oldest and the newest Kubernetes it is for, of the
# Gateway API and of the Prometheus operator. What it downloads and packages
# goes to hack/chart/.run.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
RUN="$HERE/.run"
# shellcheck source=pins.env disable=SC1091
. "$HERE/pins.env"
helm() { "$HERE/helm.sh" "$@"; }

command rm -rf "$RUN/package"
mkdir -p "$RUN/package" "$RUN/schemas"
for values in minimal full; do
  helm lint --strict --quiet charts/saravus -f "hack/chart/values/$values.yaml"
done

# The rules enter the package through a link.
OUT="$RUN/package" helm package charts/saravus -d /out
tar -xzf "$RUN/package/saravus-0.0.0.tgz" -C "$RUN/package"
(cd "$HERE/../.." && PACKAGED="$RUN/package/saravus" go test -count=1 -tags chart ./hack/chart)

for values in minimal full; do
  helm template saravus charts/saravus -n saravus -f "hack/chart/values/$values.yaml" >"$RUN/$values.yaml"
  for version in 1.30.0 1.37.0; do
    docker run --rm -i -u "$(id -u):$(id -g)" -v "$RUN/schemas:/schemas" "$KUBECONFORM_IMAGE" \
      -strict -summary -cache /schemas -kubernetes-version "$version" \
      -schema-location "$KUBERNETES_SCHEMAS/{{.NormalizedKubernetesVersion}}-standalone{{.StrictSuffix}}/{{.ResourceKind}}{{.KindSuffix}}.json" \
      -schema-location "$CRD_SCHEMAS/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json" - <"$RUN/$values.yaml"
  done
done
