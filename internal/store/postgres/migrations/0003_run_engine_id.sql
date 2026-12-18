-- Copyright The saravus Authors
-- SPDX-License-Identifier: Apache-2.0

-- The engine's own ID for a run, such as a Flink job ID, and the time of
-- the event it comes from; empty and NULL until an event gives one.
ALTER TABLE runs ADD COLUMN engine_id text NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN engine_at timestamptz;
