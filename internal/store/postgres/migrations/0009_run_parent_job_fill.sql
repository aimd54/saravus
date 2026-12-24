-- Copyright The saravus Authors
-- SPDX-License-Identifier: Apache-2.0

-- A run ID belongs to one job here, which is then the parent's. Alone in its
-- migration, so that events are recorded meanwhile.
UPDATE runs r SET parent_namespace = p.job_namespace, parent_name = p.job_name
FROM runs p
WHERE r.parent <> '' AND r.parent_name = ''
  AND p.id = CASE WHEN pg_input_is_valid(r.parent, 'uuid') THEN r.parent::uuid END
  AND p.id::text = r.parent;
