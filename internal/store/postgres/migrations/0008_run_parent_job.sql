-- Copyright The saravus Authors
-- SPDX-License-Identifier: Apache-2.0

-- The job of a run's parent, empty when it is not known.
ALTER TABLE runs
  ADD COLUMN parent_namespace text NOT NULL DEFAULT '',
  ADD COLUMN parent_name      text NOT NULL DEFAULT '';
