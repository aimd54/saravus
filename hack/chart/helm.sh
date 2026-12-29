#!/usr/bin/env bash
# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Runs the pinned helm in a container, with the repository read-only as its
# directory: helm.sh ARGUMENTS... Without KUBECONFIG_FILE it has no network.
# With it, helm reaches the cluster of that file. OUT names a directory to
# mount, writable, at /out.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=pins.env disable=SC1091
. "$HERE/pins.env"
args=(--rm -i -u "$(id -u):$(id -g)" -e HOME=/tmp -v "$HERE/../..:/src:ro" -w /src)
if [[ -n "${KUBECONFIG_FILE:-}" ]]; then
  args+=(--network host -v "$KUBECONFIG_FILE:/kubeconfig:ro" -e KUBECONFIG=/kubeconfig)
else
  args+=(--network none)
fi
if [[ -n "${OUT:-}" ]]; then args+=(-v "$OUT:/out"); fi
exec docker run "${args[@]}" "$HELM_IMAGE" "$@"
