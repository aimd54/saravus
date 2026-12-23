#!/usr/bin/env bash
# Copyright The saravus Authors
# SPDX-License-Identifier: Apache-2.0
#
# Builds and tests the token providers in the pinned containers. What it
# builds goes to senders/build/dist: saravus-openlineage.jar, for Spark and
# Flink, and saravus_openlineage.py, for Airflow. The jar is built twice
# and must come out the same.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BUILD="$HERE/build"
# shellcheck source=pins.env disable=SC1091
. "$HERE/pins.env"
die() { printf 'senders: FAILED: %s\n' "$*" >&2; exit 1; }

# The clients tested here are of the version the engines are tested with.
version="$(basename "$OPENLINEAGE_JAVA_JAR" .jar)"
version="${version#openlineage-java-}"
for client in "openlineage-spark_2.13-$version.jar" "openlineage-flink-$version.jar"; do
  grep -qF "/$client" "$HERE/../hack/characterize/pins.env" || die "hack/characterize/pins.env does not name $client"
done
for file in requirements.in requirements.txt; do
  grep -qE "^openlineage-python==${version//./\\.}( |\$)" "$HERE/python/$file" || die "python/$file does not name openlineage-python $version"
done

command rm -rf "$BUILD/work" "$BUILD/dist"
mkdir -p "$BUILD"/{deps,work,dist}

# fetch URL SHA256: download URL into build/deps once, and check its
# digest every time.
fetch() {
  local file
  file="$BUILD/deps/$(basename "$1")"
  if [[ ! -f "$file" ]]; then
    curl -fsSL --retry 3 -o "$file.part" "$1"
    command mv -f "$file.part" "$file"
  fi
  echo "$2  $file" | sha256sum -c --quiet - || die "$file: its digest differs from pins.env"
}
fetch "$OPENLINEAGE_JAVA_JAR" "$OPENLINEAGE_JAVA_SHA256"
fetch "$JUNIT_JAR" "$JUNIT_SHA256"

run() { docker run --rm -u "$(id -u):$(id -g)" -e HOME=/tmp -v "$HERE:/senders:ro" -v "$BUILD:/build" "$@"; }

run --network none -v "$HERE/../LICENSE:/LICENSE:ro" \
  -e CLIENT="/build/deps/$(basename "$OPENLINEAGE_JAVA_JAR")" -e JUNIT="/build/deps/$(basename "$JUNIT_JAR")" \
  "$JDK_IMAGE" bash /senders/java/build.sh || die "the Java provider"

# The packages are installed again only when requirements.txt changes.
packages="$BUILD/deps/python-$(cat "$HERE/pins.env" "$HERE/python/requirements.txt" | sha256sum | cut -c1-16)"
if [[ ! -d "$packages" ]]; then
  run "$PYTHON_IMAGE" pip install --quiet --no-cache-dir --disable-pip-version-check --require-hashes --only-binary :all: \
    --target "/build/work/packages" -r /senders/python/requirements.txt || die "installing the Python packages"
  command mv -T "$BUILD/work/packages" "$packages"
fi
command cp -f "$HERE/python/saravus_openlineage.py" "$BUILD/dist/"
run --network none -e PYTHONDONTWRITEBYTECODE=1 -e PYTHONPATH="/build/dist:/build/deps/$(basename "$packages")" \
  "$PYTHON_IMAGE" python -P /senders/python/test_saravus_openlineage.py || die "the Python provider"

(cd "$BUILD/dist" && sha256sum -- *)
