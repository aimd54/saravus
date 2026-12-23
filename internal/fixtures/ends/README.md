# How Flink's jobs end

What OpenLineage's listener sent for three detached streaming jobs, one
cancelled, one failed and one finished, with
`openlineage.flink.enableDetachedJobTracking` and
`openlineage.flink.disableCheckpointTracking` both `true`.
`make characterize-ends` makes them; edit nothing here by hand.

- `http/`: each request as the recorder received it, named as in
  [`../recorded`](../recorded/README.md). The tables are Flink's `datagen`
  and `blackhole`.
- `manifest.json`: the pins they were made with and each file's SHA-256.

Each job has a START, sent by the SQL client that submitted it, and one
event that ends its run, sent by the JobManager. The cancelled job
completed several checkpoints, and no event says so. The finished job's
START calls it `BATCH`, since its source is bounded.
