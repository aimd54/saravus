#!/usr/bin/env bash
# Copyright The saravus Authors
# SPDX-License-Identifier: Apache-2.0
#
# Runs in the JDK's container, started by ../check.sh: compiles the
# provider, tests it, and writes /build/dist/saravus-openlineage.jar.
set -euo pipefail
export LC_ALL=C.UTF-8 TZ=UTC
shopt -s globstar

# The entries' order and dates are fixed, so that the same sources and JDK
# give the same bytes.
build() {
  mkdir -p "$1/META-INF"
  javac --release 11 -cp "$CLIENT" -d "$1" /senders/java/main/**/*.java
  cp /senders/LICENSE "$1/META-INF/LICENSE"
  (cd "$1" && find . -type f -printf '%P\n' | sort > ../entries &&
    jar --create --file "$1.jar" --date 2026-01-01T00:00:00Z --no-compress @../entries)
}
work=/build/work/java
mkdir -p "$work"
build "$work/first"
build "$work/second"
cmp "$work/first.jar" "$work/second.jar"

# The jar holds the provider, the licence and the manifest alone.
diff <(jar --list --file "$work/first.jar" | grep -v '/$' | sort) - <<'LIST'
META-INF/LICENSE
META-INF/MANIFEST.MF
io/github/aimd54/saravus/openlineage/FileTokenProvider.class
LIST
mkdir -p "$work/licence"
(cd "$work/licence" && jar --extract --file "$work/first.jar" META-INF/LICENSE)
cmp "$work/licence/META-INF/LICENSE" /senders/LICENSE
grep -q 'Apache License' "$work/licence/META-INF/LICENSE" || { echo "the jar does not hold the Apache License" >&2; exit 1; }

javac -cp "$work/first.jar:$CLIENT:$JUNIT" -d "$work/tests" /senders/java/test/**/*.java
java -jar "$JUNIT" execute --class-path "$work/first.jar:$CLIENT:$work/tests" --scan-class-path "$work/tests" \
  --fail-if-no-tests --disable-banner --details=tree --details-theme=ascii --disable-ansi-colors
cp "$work/first.jar" /build/dist/saravus-openlineage.jar
