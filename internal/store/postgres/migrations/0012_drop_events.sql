-- Copyright The saravus Authors
-- SPDX-License-Identifier: Apache-2.0

-- migrate: needs 11
-- Raw events are in raw_events. The binary that knows migration 11 only reads
-- this table and goes on without it.
DROP TABLE events;
