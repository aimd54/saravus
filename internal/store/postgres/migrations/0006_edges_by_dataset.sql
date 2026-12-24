-- Copyright The saravus Authors
-- SPDX-License-Identifier: Apache-2.0

-- Alone in its migration, so that it never waits for one table while it
-- holds another, which an event being recorded may do too.
CREATE INDEX edges_by_dataset ON edges (dataset_namespace, dataset_name);
