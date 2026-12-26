-- Copyright The saravus Authors
-- SPDX-License-Identifier: Apache-2.0

-- migrate: needs 10
-- Events as they came, in a part for each day, in UTC, on which intake
-- received them. The store makes the parts, ahead of their day, and drops them
-- whole. The table events holds those recorded before this one; the binary
-- that knows migration 10 writes there.
CREATE TABLE raw_events (
  key         text        COLLATE "C" NOT NULL,
  day         date        NOT NULL,
  received_at timestamptz NOT NULL,
  event_time  timestamptz NOT NULL,
  sender      text        NOT NULL,
  team        text        NOT NULL,
  raw         bytea       NOT NULL,
  PRIMARY KEY (key, day)
) PARTITION BY LIST (day);
