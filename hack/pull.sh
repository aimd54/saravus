#!/usr/bin/env bash
# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Pulls images that are not here yet, so that docker run finds them:
# pull.sh IMAGE... Asks again only when the registry limits, fails or
# cannot be reached. Any other failure, such as a missing image or a wrong
# digest, ends at once. PULL_WAITS lists the seconds between the tries.
set -euo pipefail

[[ $# -gt 0 ]] || { echo "usage: pull.sh IMAGE..." >&2; exit 2; }
read -ra waits <<<"${PULL_WAITS:-5 15 30}"
passing=': (429|5[0-9][0-9])( |$)|toomanyrequests|i/o timeout|TLS handshake timeout|deadline exceeded|Client\.Timeout'
passing+='|connection reset by peer|connection refused|unexpected EOF|: EOF$|server misbehaving'

for image in "$@"; do
  if docker image inspect "$image" >/dev/null 2>&1; then continue; fi
  for wait in "${waits[@]}" ""; do
    if said="$(docker pull --quiet "$image" 2>&1)"; then
      echo "pull: $image"
      break
    fi
    printf '%s\n' "$said" >&2
    if [[ -z "$wait" ]] || ! grep -qE "$passing" <<<"$said"; then
      echo "pull: FAILED: $image" >&2
      exit 1
    fi
    echo "pull: $image: again in $wait s" >&2
    sleep "$wait"
  done
done
