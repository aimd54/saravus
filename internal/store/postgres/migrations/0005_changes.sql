-- Copyright The saravus Authors
-- SPDX-License-Identifier: Apache-2.0

-- The hops each transaction changed, written by that transaction. run is
-- set when a run of the job changed: the runs below it read from it.
CREATE TABLE changes (
  part      integer     NOT NULL,
  xid       xid8        NOT NULL DEFAULT pg_current_xact_id(),
  at        timestamptz NOT NULL DEFAULT now(),
  kind      text        NOT NULL CHECK (kind IN ('dataset', 'job')),
  namespace text        NOT NULL,
  name      text        NOT NULL,
  run       uuid
) PARTITION BY LIST (part);

CREATE INDEX changes_by_xid ON changes (xid);

CREATE TABLE changes_1 PARTITION OF changes FOR VALUES IN (1);

-- The parts of changes. The one that is not closed is written to. A closed
-- part holds no row that a snapshot seeing closed_by does not see. Of the
-- dropped parts, only the newest is kept here.
CREATE TABLE change_parts (
  part      integer     PRIMARY KEY,
  opened_at timestamptz NOT NULL DEFAULT now(),
  closed_at timestamptz,
  closed_by xid8,
  row_count bigint,
  dropped   boolean     NOT NULL DEFAULT false
);

CREATE UNIQUE INDEX change_parts_open ON change_parts ((closed_by IS NULL)) WHERE closed_by IS NULL;

INSERT INTO change_parts (part) VALUES (1);
