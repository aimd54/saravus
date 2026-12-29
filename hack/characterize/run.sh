#!/usr/bin/env bash
# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Records what each engine sends through OpenLineage over a small run of
# the scenario, then writes the recordings into internal/fixtures/recorded
# and regenerates docs/characterization.md. Every step waits on state that
# must be present; a step that does not reach it fails the run, and a
# failed run writes nothing into the repository.
#
#   hack/characterize/run.sh [--keep] [--until STAGE]
#
# --keep leaves the containers running; --until stops after the first
# stage whose file name contains STAGE (for example --until infra).
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# The stages read these three.
# shellcheck disable=SC2034
ROOT="$(cd "$HERE/../.." && pwd)"
# shellcheck disable=SC2034
RUN="$HERE/.run"
# shellcheck disable=SC2034
POLARIS="http://127.0.0.1:18181"
# shellcheck source=lib.sh
. "$HERE/lib.sh"

keep=0
until=""
while (($#)); do
  case "$1" in
    --keep) keep=1 ;;
    --until) until="$2"; shift ;;
    *) die "unknown argument $1" ;;
  esac
  shift
done

set -a
# shellcheck source=pins.env
. "$HERE/pins.env"
set +a
HOST_UID="$(id -u)"
HOST_GID="$(id -g)"
export HOST_UID HOST_GID

cleanup() {
  if ((keep)); then
    log "containers left running (--keep); stop them with: docker compose -p saravus-char down -v"
  else
    dc down -v --remove-orphans >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

for stage in "$HERE"/stages/*.sh; do
  name="$(basename "$stage" .sh)"
  log "stage $name"
  # shellcheck source=/dev/null
  . "$stage"
  if [[ -n "$until" && "$name" == *"$until"* ]]; then
    log "stopped after $name (--until $until)"
    exit 0
  fi
done
log "done"
