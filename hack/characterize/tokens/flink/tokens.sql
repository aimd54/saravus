-- Copyright The saravus Authors
-- SPDX-License-Identifier: Apache-2.0
--
-- A streaming job that runs until it is cancelled; its checkpoints make
-- the JobManager send RUNNING events.
SET 'pipeline.name' = 'token-stream';
CREATE TEMPORARY TABLE numbers (n INT) WITH ('connector' = 'datagen', 'rows-per-second' = '1');
CREATE TEMPORARY TABLE nowhere (n INT) WITH ('connector' = 'blackhole');
INSERT INTO nowhere SELECT n FROM numbers;
