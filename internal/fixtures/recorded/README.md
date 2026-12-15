# Recorded events

What unmodified engines sent through OpenLineage while running a small
version of the scenario in the characterization harness
(`hack/characterize/`): Flink streaming orders from Kafka into
`ingest.orders`; Airflow scheduling a daily Spark job that writes
`gold.revenue`, on schedule, by hand, and once failing on purpose; Trino
reading `gold.revenue`, writing `gold.revenue_by_day`, and failing one
insert on purpose.

- `http/`: each request as the recorder received it. `NNNN-<engine>.json`
  is the body, byte for byte; `NNNN-<engine>.meta.json` describes the
  request (engine, method, path, time, length, headers without
  credentials). `NNNN` is the arrival order across engines.
- `log/flink.log`: the lines of Flink's JobManager log that carry an
  event, as its console transport wrote them. They are the events that
  end a run; Flink sends START from the SQL client, which logs elsewhere.
- `catalog/`: each table as the Iceberg REST catalog returned it after
  the run, snapshot summaries included.
- `manifest.json`: the pins the recording was made with, the platform,
  the date, the SHA-256 of every file above, and the runs that never
  ended.

`make check` fails if a file differs from the manifest, if the manifest's
pins differ from `hack/characterize/pins.env`, or if
`docs/characterization.md` no longer describes these files. To record
again, run `mise exec -- make characterize`.
