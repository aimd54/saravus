-- Copyright The saravus Authors
-- SPDX-License-Identifier: Apache-2.0

-- A hash holds a parent of any length. Alone in its migration, as the index
-- on edges is.
CREATE INDEX runs_by_parent ON runs USING hash (parent) WHERE parent <> '';
