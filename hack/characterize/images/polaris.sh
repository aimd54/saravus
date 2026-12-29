#!/usr/bin/env bash
# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Builds Polaris's image from the pinned commit with its own Gradle build
# and Dockerfile, as the invoking user, unless the image exists. Reads
# POLARIS_REPOSITORY, POLARIS_COMMIT, POLARIS_BUILDER and POLARIS_IMAGE.
set -euo pipefail
run="$1"
src="$run/polaris-src"
if [[ ! -d "$src" ]]; then
  git clone --quiet "$POLARIS_REPOSITORY" "$src"
fi
if [[ "$(git -C "$src" rev-parse HEAD)" != "$POLARIS_COMMIT" ]]; then
  git -C "$src" fetch --quiet origin "$POLARIS_COMMIT"
  git -C "$src" checkout --quiet --detach "$POLARIS_COMMIT"
fi
[[ "$(git -C "$src" rev-parse HEAD)" == "$POLARIS_COMMIT" ]] || { echo "polaris: $src is not at $POLARIS_COMMIT" >&2; exit 1; }
[[ -z "$(git -C "$src" status --porcelain --untracked-files=no)" ]] || { echo "polaris: $src has local changes" >&2; exit 1; }
if docker image inspect "$POLARIS_IMAGE" >/dev/null 2>&1; then
  exit 0
fi
mkdir -p "$run/gradle-home"
docker run --rm -u "$(id -u):$(id -g)" -e HOME=/gradle -e GRADLE_USER_HOME=/gradle \
  -v "$src:/src" -v "$run/gradle-home:/gradle" -w /src "$POLARIS_BUILDER" \
  ./gradlew --no-daemon :polaris-server:assemble :polaris-server:quarkusAppPartsBuild --rerun \
  > "$run/polaris-build.log" 2>&1
(cd "$src" && docker build -f runtime/server/src/main/docker/Dockerfile.jvm -t "$POLARIS_IMAGE" runtime/server) \
  > "$run/polaris-image.log" 2>&1
docker image inspect "$POLARIS_IMAGE" >/dev/null
