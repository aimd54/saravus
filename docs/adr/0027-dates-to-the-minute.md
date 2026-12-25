# ADR-0027: Jobs and datasets are dated to the minute

- Status: accepted
- Date: 2026-12-25
- Deciders: aimd54

## Context

Every event wrote `last_seen` of its job and of each dataset it names. A
write locks the row until the transaction has reached the disk, so events
that name one dataset were saved one after the other, each waiting for the
flush of the one before. Tables that most jobs read are named by most events.

Nothing shows `last_seen` of a job or a dataset. Only `Prune` reads it, to
delete what was not seen for a year.

## Decision

- `last_seen` of a job and of a dataset is the minute of the latest event.
- The row of a job or a dataset is written only when the event changes it. An
  event first reads it without a lock. When it finds nothing to change, it
  goes on: what another transaction changes meanwhile only moves the row
  further.
- Events of one minute that disagree on a dataset's team and topic are settled
  by what they say, as ADR-0018 does for events of one time. The minute follows
  from each event alone, so the rows still do not depend on the order of the
  events.
- `kind_at`, the time a job's kind and integration come from, stays exact.
  Airflow and a Spark application it runs may give their events one job name,
  and the last one says what the job is and where its links lead (ADR-0031). A
  later event that gives a kind therefore writes the job's row.
- `first_seen` stays exact, since listings are ordered by it. An edge's and a
  run's times stay exact too.
- A transaction that Postgres ends for a deadlock, or that finds a job or a
  dataset pruned after it read it, is done again, up to five times in all.

This extends ADR-0005 and ADR-0018.

## Alternatives

- **An exact date, written at most once a minute:** which event is written
  would depend on the order they arrive in, and so would the rows.
- **`kind_at` to the minute too:** a job that Airflow and Spark both name would
  be called `SPARK` whenever both end in one minute, by the greatest value.
- **`ON CONFLICT DO UPDATE` with a condition:** Postgres locks the row even when
  the condition is false.
- **Rows of observations, merged later:** every reader would have to merge
  them, or wait for whoever does.

## Consequences

- A busy dataset is written once a minute instead of once an event.
- With 32 senders whose events all name one dataset, the store saved about
  1,800 events a second, against 140 before. Events that share no row stayed at
  about 1,900 a second. Events of one job stayed at about 150, since each still
  writes the job's row and its edges. These are medians of five rounds of 3
  seconds that alternated the two builds, on 2026-12-25, against Postgres 18.6
  in a container on the same machine, with Go 1.27.4, `CGO_ENABLED=0` and
  `-trimpath`.
- When two events of one minute disagree on a dataset's team, the greatest
  value counts and not the later one, until an event of another minute.
- `last_seen` can be up to a minute before `first_seen`, and a job or a
  dataset can be deleted up to a minute before its year is over.
- Rows recorded before this change keep their seconds until an event of a
  later minute. No migration is needed.
