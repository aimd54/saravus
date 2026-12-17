# ADR-0012: Health is judged on read, from a job's outermost runs

- Status: accepted
- Date: 2026-12-17
- Deciders: aimd54

## Context

A hop needs a state: ok, late, failed or unknown. Lateness needs a
cadence, learned from earlier runs. Two facts from the recorded events
(`internal/fixtures/recorded`) shape how runs can be read:

- An Airflow DAG and the Spark application it starts can have the same
  job name. The application's run starts after the DAG's and completes
  even when the DAG's run fails, so the job's newest run says the
  opposite of what happened.
- Only Airflow's scheduled runs carry a schedule, and only Airflow's
  failures carry a message. The Spark runs below them carry neither.

## Decision

- `web` learns cadences and judges hops each time it draws a journey,
  from the runs in the store (`internal/health`). Nothing learned is
  stored.
- A run below another run of the same job is a part of that run. A job is
  judged by its outermost runs, and a run without a schedule or an error
  message takes it from the nearest run above that has one.
- A cadence takes 5 completed runs and is read from the last 14: the
  scheduled start plus the median delay to the end, or without a schedule
  the last end plus the median interval. A job with a schedule is judged
  by it alone. Late is past the expected end by more than three median
  absolute deviations, and by at least 10 minutes. Intervals of whole
  days are counted in a configured time zone.
- A job whose runs are too few or too irregular is unknown, with the
  reason.
- A table is late when a job writing it is past due. When some of its
  writers report rows, the others are ignored, since a job that only
  creates a table completes without writing to it.
- A hop downstream of a late or failed one is at risk, and names the
  nearest one that no other late or failed hop feeds.
- An edge is drawn until it has gone unseen for twice its job's interval,
  and at least 7 days. A running stream's edges stay, since it names its
  datasets only when it starts. A dashboard's fade once it has been
  viewed for that long without them.

## Alternatives

- **A background learner that stores cadences:** cheaper reads, for a
  table, a leader election between replicas and an alert for a stalled
  learner. A cadence is a median over 14 rows that the journey reads
  anyway.
- **The newest run of a job, whatever is above it:** shows a failed night
  as a success.
- **The worst of a run's parts:** a failed attempt that a retry recovered
  would stay failed.
- **The integration as part of a job's identity:** the DAG and the
  application would be two jobs, at the price of changing every recorded
  job's identity.

## Consequences

- Health is never older than the journey that shows it.
- Each journey reads the runs of every job, one query per job.
- A weekday schedule shows its weekends as irregular intervals, so such a
  job is unknown, not late every Saturday. With fewer than two
  weekends in its history it can be called late on one.
- A Trino query is a job with one run, so it never has a cadence, and a
  table written only by such queries is unknown.
- Streams and topics stay unknown until metrics are read.
