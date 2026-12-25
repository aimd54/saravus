#!/usr/bin/env bash
# Copyright The saravus Authors
# SPDX-License-Identifier: Apache-2.0
#
# Runs the Go tests tagged postgres against a throwaway Postgres in a
# container, then removes it. The exit status is the tests'.
set -euo pipefail

image="${POSTGRES_IMAGE:?POSTGRES_IMAGE is not set}"
name="saravus-test-postgres-$$"
docker run -d --rm --name "$name" -e POSTGRES_PASSWORD=saravus \
  -p 127.0.0.1::5432 "$image" >/dev/null
trap 'docker rm -f "$name" >/dev/null 2>&1 || true' EXIT

for _ in $(seq 1 60); do
  if docker exec "$name" pg_isready -U postgres -h 127.0.0.1 >/dev/null 2>&1; then
    break
  fi
  sleep 0.5
done
docker exec "$name" pg_isready -U postgres -h 127.0.0.1 >/dev/null

port="$(docker port "$name" 5432/tcp | head -n1 | sed 's/.*://')"
export SARAVUS_TEST_POSTGRES="postgres://postgres:saravus@127.0.0.1:${port}/postgres?sslmode=disable"
go test -race -count=1 -timeout 10m -tags postgres ./internal/store/postgres/... ./internal/cli/... ./internal/relay/... ./internal/replay/... ./internal/storesrc/...
# This one crashes the server, so it runs alone.
go test -race -count=1 -timeout 5m -tags postgres,crash -run 'SurvivesACrash$' ./internal/store/postgres
