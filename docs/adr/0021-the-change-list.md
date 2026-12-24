# ADR-0021: Changes are a list in Postgres, read once a second

- Status: accepted
- Date: 2026-12-24
- Deciders: aimd54

## Context

ADR-0005 ends each event's transaction with `pg_notify`, and `web` holds
a `LISTEN` connection. Two things are wrong with that:

- Postgres commits the transactions that notify one at a time, so they do
  not share a flush to disk. Senders that touch different rows still wait
  for each other.
- A notification says that something changed, not what. It is also lost
  when nobody listens, so a reader that was away cannot tell what it missed.

A list written with the events answers both, if its reader misses nothing.
Transactions do not commit in the order they began, so a reader that keeps
the highest number it has read misses a row with a lower number that
commits later.

## Decision

- A table, `changes`, holds the hops each transaction changed, written by
  that transaction. An event notes its job and the datasets it names,
  whether or not a journey will look different.
- `Prune` notes each hop whose runs, edges or row it deletes.
- A run gives its schedule and its error to the runs below it (ADR-0012),
  so changing it changes those jobs too. The list keeps the run, and the
  reader looks for the jobs below it, up to 10 levels.
- A reader keeps the Postgres snapshot of its last read and asks for the
  rows of the transactions which that snapshot did not see. It neither
  misses a row nor waits for one, whatever the order of commits.
- Rows are kept for an hour, or up to 5 million of them, in partitions that
  are dropped whole. `intake` opens and drops them.
- A reader is told to load everything when the list cannot say what it
  missed: rows it did not see have been dropped, over a million rows came
  since, its snapshot is ahead of the database, or the database is another
  one. A database is known by its system identifier, its timeline, and the
  identifiers of the database and the table. The timeline changes at a
  failover or a restore from a backup.
- `web` reads the list once a second while a journey is open, once for all
  open journeys. This replaces `pg_notify` and `LISTEN` in ADR-0005, and its
  choice against polling: a journey waits up to a second longer for an
  event. The rest of that record stands.
- The memory store does the same with a counter.

## Alternatives

- **`pg_notify` after the commit, for several events at once:** removes the
  wait, but still does not say what changed, and a crash between the two
  loses the signal.
- **`pg_notify` with the hops' names:** its payload is limited to 8000
  bytes, and a reader that was away still misses it.
- **A sequence number, with the reader waiting for gaps to fill:** a
  transaction that rolled back leaves a gap that never does.
- **Logical replication:** gives changes in commit order, but needs
  `wal_level = logical`, a role that may replicate, and a slot that keeps
  the log on disk while `web` is down.
- **Writing the jobs below a changed run with the event:** the event does
  not see a run recorded below by a transaction under way at the same time,
  so that job would not be noted. Locking every run above would prevent it,
  at intake's cost.

## Consequences

- Eight senders recording events for jobs and datasets of their own reached
  a median of 732 events a second, against 181 with `pg_notify`, over five
  alternating rounds against Postgres 18.6 in a container on 2026-12-24.
  One sender, or eight that name the same dataset, were no faster: those
  still wait for one flush, or for each other's row.
- Each event writes a few more rows, and the disk holds up to an hour of
  them. They are dropped with their partition and need no vacuum.
- Opening and dropping a partition takes a lock that makes events wait, up
  to a second when a long read is under way.
- The upgrade builds an index on `edges` and one on `runs`, each in a
  migration of its own. An event writes to both tables in one transaction,
  so a migration that held one and waited for the other could deadlock with
  it. Events wait while an index is built. With 5,000 jobs, 25,000 edges
  and 90 days of daily runs, that took 0.04 s for `edges` and 0.5 s for
  `runs`, against Postgres 18.6 in a container on 2026-12-24.
- While `web` and `intake` run different versions during an upgrade, open
  journeys are updated every `--refresh` only.
- A transaction left open, in any database of the server, does not hold the
  reader back.
- Changing recorded rows by hand is not noted.
