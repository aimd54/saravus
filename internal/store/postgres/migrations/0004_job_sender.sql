-- Copyright The saravus Authors
-- SPDX-License-Identifier: Apache-2.0

-- The listed sender whose event first recorded the job; empty, which matches
-- no sender, for any other sender and for a job recorded before this column.
ALTER TABLE jobs ADD COLUMN sender text NOT NULL DEFAULT '';
