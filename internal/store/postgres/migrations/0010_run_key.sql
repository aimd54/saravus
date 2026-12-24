-- Copyright The saravus Authors
-- SPDX-License-Identifier: Apache-2.0

LOCK TABLE runs IN ACCESS EXCLUSIVE MODE;

-- The runs recorded after the migration before this one read the table.
UPDATE runs r SET parent_namespace = p.job_namespace, parent_name = p.job_name
FROM runs p
WHERE r.parent <> '' AND r.parent_name = ''
  AND p.id = CASE WHEN pg_input_is_valid(r.parent, 'uuid') THEN r.parent::uuid END
  AND p.id::text = r.parent;

-- The ID comes first: a parent is looked up by it.
ALTER TABLE runs DROP CONSTRAINT runs_pkey, ADD PRIMARY KEY (id, job_namespace, job_name);

-- The runs below one are looked up by its key. A hash holds names of any
-- length.
DROP INDEX runs_by_parent;
CREATE INDEX runs_by_parent ON runs USING hash ((ARRAY[parent, parent_namespace, parent_name])) WHERE parent <> '' AND parent_name <> '';
