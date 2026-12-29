# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# The object store, the catalog lake with namespaces ingest and gold, the
# topic orders, and the recorder.
dc up -d recorder scm om datanode s3g polaris kafka > "$RUN/up-infra.log" 2>&1 || die "starting (see $RUN/up-infra.log)"

REC="http://$(dc port recorder 5000)"
wait_for "the recorder answers" 60 curl -fsS "$REC/healthz"

ozone_ready() { dc exec -T scm ozone admin safemode status | grep 'out of safe mode' >/dev/null; }
wait_for "Ozone is out of safe mode" 300 ozone_ready
if ! dc exec -T om ozone sh volume info /s3v >/dev/null 2>&1; then
  dc exec -T om ozone sh volume create /s3v
fi
dc exec -T om ozone sh bucket create /s3v/warehouse
dc exec -T om ozone sh bucket info /s3v/warehouse >/dev/null || die "the bucket warehouse is missing"

wait_for "Polaris issues a token" 180 polaris_token
# shellcheck disable=SC2034 # polaris_api reads it
TOKEN="$(polaris_token)"
polaris_api POST /api/management/v1/catalogs '{"catalog": {"type": "INTERNAL", "name": "lake",
  "properties": {"default-base-location": "s3://warehouse/lake/"},
  "storageConfigInfo": {"storageType": "S3", "allowedLocations": ["s3://warehouse/"],
    "region": "us-east-1", "endpoint": "http://s3g:9878", "pathStyleAccess": true,
    "stsUnavailable": true}}}' >/dev/null
polaris_api PUT /api/management/v1/catalogs/lake/catalog-roles/catalog_admin/grants \
  '{"grant": {"type": "catalog", "privilege": "CATALOG_MANAGE_CONTENT"}}' >/dev/null
polaris_api PUT /api/management/v1/principal-roles/service_admin/catalog-roles/lake \
  '{"catalogRole": {"name": "catalog_admin"}}' >/dev/null
for ns in ingest gold probe; do
  polaris_api POST /api/catalog/v1/lake/namespaces "{\"namespace\": [\"$ns\"]}" >/dev/null
done

# A table created and read back proves Polaris writes to the object store.
polaris_api POST /api/catalog/v1/lake/namespaces/probe/tables '{"name": "t",
  "schema": {"type": "struct", "fields": [{"id": 1, "name": "x", "required": false, "type": "int"}]}}' >/dev/null
location="$(polaris_api GET /api/catalog/v1/lake/namespaces/probe/tables/t | json 'd["metadata-location"]')"
[[ "$location" == s3://warehouse/lake/* ]] || die "the probe table's metadata is at $location"
polaris_api DELETE /api/catalog/v1/lake/namespaces/probe/tables/t >/dev/null
polaris_api DELETE /api/catalog/v1/lake/namespaces/probe >/dev/null

kafka_topics() { dc exec -T kafka /opt/kafka/bin/kafka-topics.sh --bootstrap-server kafka:9092 "$@"; }
wait_for "Kafka lists its topics" 120 kafka_topics --list
kafka_topics --create --topic orders --partitions 1 --replication-factor 1 >/dev/null
kafka_topics --list | grep -x orders >/dev/null || die "the topic orders is missing"

[[ "$(find "$RUN/recordings" -type f | wc -l)" -eq 0 ]] || die "something was recorded before any engine ran"
