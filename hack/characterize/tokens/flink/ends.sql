-- Copyright The saravus Authors
-- SPDX-License-Identifier: AGPL-3.0-only
--
-- Three streaming jobs: one runs until it is cancelled, one divides by
-- zero on its first row, and one finishes after ten rows, one a second.
CREATE TEMPORARY TABLE numbers (n INT) WITH ('connector' = 'datagen', 'rows-per-second' = '1');
CREATE TEMPORARY TABLE ten_numbers (n INT) WITH ('connector' = 'datagen', 'rows-per-second' = '1', 'number-of-rows' = '10');
CREATE TEMPORARY TABLE nowhere (n INT) WITH ('connector' = 'blackhole');
SET 'pipeline.name' = 'stream-cancelled';
INSERT INTO nowhere SELECT n FROM numbers;
SET 'pipeline.name' = 'stream-failed';
INSERT INTO nowhere SELECT 1 / (n - n) FROM numbers;
SET 'pipeline.name' = 'stream-finished';
INSERT INTO nowhere SELECT n FROM ten_numbers;
