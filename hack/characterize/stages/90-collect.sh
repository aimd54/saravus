# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# Once the recorder has been quiet for fifteen seconds: the recordings,
# Flink's logged events and the catalog's tables are assembled in
# .run/out, searched for values from this workstation, given a manifest
# and described in Markdown. Only then are internal/fixtures/recorded and
# docs/characterization.md replaced.
files() { find "$RUN/recordings" -type f | wc -l; }
quiet() {
  local before
  before="$(files)"
  sleep 15
  (($(files) == before && before > 0))
}
wait_for "the recorder has been quiet for 15s" 300 quiet

out="$RUN/out"
command rm -rf "$out"
mkdir -p "$out/http" "$out/log" "$out/catalog"
command cp -f "$RUN/recordings/"* "$out/http/"

dc logs --no-log-prefix jobmanager > "$RUN/flink-jobmanager.log" 2>&1
grep -F '"eventType"' "$RUN/flink-jobmanager.log" > "$out/log/flink.log" || die "no event in Flink's log"

# shellcheck disable=SC2034 # polaris_api reads it
TOKEN="$(polaris_token)"
for table in ingest.orders gold.revenue gold.revenue_by_day; do
  polaris_api GET "/api/catalog/v1/lake/namespaces/${table%%.*}/tables/${table#*.}" > "$out/catalog/$table.json" ||
    die "reading $table from the catalog"
done

needles=(-needle "$HOME" -needle "$ROOT" -needle "$(uname -n)" -needle "$(uname -r)")
user="$(id -un)"
if ((${#user} >= 3)); then
  needles+=(-needle "$user")
else
  log "the username is too short to search for; read the recording for it by eye"
fi
addresses="$(ip -o addr show scope global | awk '$2 !~ /^(docker|br-|veth)/ { split($4, a, "/"); print a[1] }')" ||
  die "listing this workstation's addresses"
while read -r address; do
  [[ -z "$address" ]] || needles+=(-needle "$address")
done <<< "$addresses"
if [[ -n "${CHAR_EXTRA_NEEDLE:-}" ]]; then
  needles+=(-needle "$CHAR_EXTRA_NEEDLE")
fi

cd "$ROOT" || die "entering $ROOT"
go run ./hack/characterize/manifest scrub -dir "$out" "${needles[@]}" || die "the recording holds values from this workstation"
platform="$(uname -s | tr '[:upper:]' '[:lower:]')/$(uname -m), Docker $(docker version --format '{{.Server.Version}}'), Compose $(docker compose version --short)"
go run ./hack/characterize/manifest write -dir "$out" -pins "$HERE/pins.env" -platform "$platform" -date "$(date -u +%F)" ||
  die "the recording is incomplete"
go run ./hack/characterize/manifest scrub -dir "$out" "${needles[@]}" || die "the manifest holds values from this workstation"
go run ./hack/characterize/tables -dir "$out" -out "$RUN/characterization.md" || die "describing the recording"

dest="$ROOT/internal/fixtures/recorded"
command rm -rf "$dest/http" "$dest/log" "$dest/catalog" "$dest/manifest.json"
command cp -rf "$out/http" "$out/log" "$out/catalog" "$out/manifest.json" "$dest/"
command cp -f "$RUN/characterization.md" "$ROOT/docs/characterization.md"
log "installed $(find "$dest/http" -name '*.json' ! -name '*.meta.json' | wc -l) recorded bodies"
