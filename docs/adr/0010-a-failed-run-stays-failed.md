# ADR-0010: A failed run stays failed

- Status: accepted
- Date: 2026-12-15
- Deciders: aimd54

## Context

ADR-0005 gives a run the outcome of its latest terminal event. When a
Spark write fails, the OpenLineage integration sends FAIL and, a few
milliseconds later, COMPLETE for the same run
(`internal/fixtures/recorded/http/0064-spark.json` and
`0065-spark.json`). Under that rule the failed write is recorded as a
success, with no error.

## Decision

A run's outcome, end, error and rows written come from one terminal
event: its latest FAIL or ABORT, or without one its latest COMPLETE. A
COMPLETE never replaces a FAIL or an ABORT, and a FAIL or an ABORT
replaces a COMPLETE, whichever arrives first. This supersedes "a run's
outcome is its latest terminal event's" in ADR-0005; the rest of that
record stands, and recording the same events in any order still gives
the same rows.

## Alternatives

- **The latest terminal event, as before:** hides every failed Spark
  write.
- **Ignoring a COMPLETE that follows a FAIL within some delay:** the
  delay would be a guess, and the outcome would depend on clocks.
- **A rule for Spark alone:** the store would need to know the sender's
  engine, and no recorded engine gives a FAIL followed by a COMPLETE
  another meaning.

## Consequences

- A failed write is shown as failed, on the job that failed.
- An engine that retried under the same run ID, and succeeded, would be
  shown as failed. No recorded engine does: Airflow, Spark, Flink and
  Trino each give a new run its own ID. The recording holds no retry, so
  this is to be checked when one is recorded.
- Outcomes recorded before this change are not rewritten.
