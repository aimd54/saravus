-- Copyright The saravus Authors
-- SPDX-License-Identifier: Apache-2.0

-- The time of the event a job's kind and integration come from; NULL
-- until an event gives them.
ALTER TABLE jobs ADD COLUMN kind_at timestamptz;
