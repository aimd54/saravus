-- Copyright The saravus Authors
-- SPDX-License-Identifier: AGPL-3.0-only
--
-- Streams the topic orders into the Iceberg table ingest.orders.
CREATE CATALOG lake WITH (
  'type' = 'iceberg',
  'catalog-type' = 'rest',
  'uri' = 'http://polaris:8181/api/catalog',
  'warehouse' = 'lake',
  'credential' = 'root:s3cr3t',
  'scope' = 'PRINCIPAL_ROLE:ALL',
  'io-impl' = 'org.apache.iceberg.aws.s3.S3FileIO',
  's3.endpoint' = 'http://s3g:9878',
  's3.path-style-access' = 'true',
  's3.access-key-id' = 'characterize',
  's3.secret-access-key' = 'characterize',
  'client.region' = 'us-east-1'
);
CREATE TABLE IF NOT EXISTS lake.ingest.orders (order_id BIGINT, amount INT, order_day STRING);
CREATE TEMPORARY TABLE orders_topic (order_id BIGINT, amount INT, order_day STRING) WITH (
  'connector' = 'kafka',
  'topic' = 'orders',
  'properties.bootstrap.servers' = 'kafka:9092',
  'properties.group.id' = 'ingest-orders',
  'scan.startup.mode' = 'earliest-offset',
  'format' = 'json'
);
SET 'pipeline.name' = 'ingest-orders';
INSERT INTO lake.ingest.orders SELECT order_id, amount, order_day FROM orders_topic;
