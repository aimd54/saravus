# ADR-0035: Raw events are kept by day, and go a day at a time

- Status: accepted
- Date: 2026-12-26
- Deciders: aimd54

## Context

`intake` keeps each event as it came, to look into what a sender really sent.
No page reads them. They are most of the database's size, and also the way a
repeated event is known: by its key, in the primary key of the table `events`.

Removing a day of them row by row writes as much as recording them did, takes
time while events are saved, and leaves space that the disk does not get back.

## Decision

- Raw events go to a new table, `raw_events`, in a part for each day, in UTC,
  on which `intake` received them. The event's own time plays no role. The key
  is the event's key and that day.
- A save looks for the keys in all parts, through their indexes, and writes to
  the part of the day.
- `intake` makes the parts for today and the next 7 days at start and with each
  hourly pass. A part is made as a table and then attached, which lets events
  go on. An event whose part is missing makes it. If that fails, it is answered
  503 with `Retry-After`, and nothing of it is recorded.
- A part is dropped once all of its day is past the limit. This needs the whole
  table for an instant. `intake` waits a second for that, then leaves the part
  for the next pass.
- `rawEventsDays` goes from 0 to 90. With 0, no raw event is written or looked
  for, and all parts go.
- Migration 11 adds the table and says that it needs 10. The table `events`
  stays: a save looks there too, and `intake` empties it by the same limit. A
  migration of the minor version after can drop it, and this binary goes on
  without it. This is ADR-0026's rule for removing a table.

This extends ADR-0005, whose raw events were in one table.

## Alternatives

- **Replacing `events` in one migration:** no release holds that table yet, but
  an `intake` of the version before would fail for as long as it runs beside
  the new one, and the events of the last days would be lost.
- **Copying the old rows into parts:** writes all of them once more, for
  rows that go within the limit by themselves.
- **A default part for days without one:** attaching the part of a day reads
  the whole default part, under a lock that stops events.
- **`DETACH ... CONCURRENTLY` before dropping:** no lock on the table, but it
  cannot be in a transaction, and one that is interrupted has to be finished by
  hand.
- **Parts for runs as well:** their key would need the month, and a job that
  runs once a year needs a run from an old part. ADR-0034 keeps runs by job.
- **Object storage:** one more client, its credentials, and a second store to
  back up, for data that nothing reads. Copying a day's part out before it goes
  needs nothing from saravus.
- **No raw events for anyone:** they are the only trace of what a sender sent.
  So 0 is a choice, and not the default.

## Consequences

- `BenchmarkRawEvents` saves 40,000 events of 5,000 jobs, in groups of 100 from
  4 workers, on a store with 5,000 raw events of 1.7 kB for each day kept, and
  then runs one pass, which drops one day:

  | Days kept | Events a second, median | Lowest and highest | One pass, median |
  |---:|---:|---|---:|
  | 0 | 7,460 | 5,629 to 19,688 | |
  | 14 | 7,426 | 5,141 to 15,946 | 101 ms |
  | 90 | 10,730 | 7,883 to 11,079 | 105 ms |

  Rounds of one row differ by more than the rows do, so this shows no cost of
  more parts, and could not show a small one. Five rounds a row, on 2026-12-26,
  against Postgres 18.6 in a container on the same machine, on Linux x86_64 with
  Go 1.27.4, `CGO_ENABLED=0` and `-trimpath`.
- A repeat is known for as long as its first copy is kept, as before. The same
  event sent to two `intake` on both sides of midnight at one instant is stored
  twice. So is any repeat with 0. The rows that journeys are drawn from are the
  same.
- Raw events stay for up to a day longer than the limit.
- While something holds `raw_events` for long, such as a dump of it, no part is
  dropped, and events wait for up to a second in each pass.
- A backup can leave the raw events out with one option of `pg_dump`, which
  keeps the definitions of the parts.
- While the version before runs beside this one, an event sent to each may be
  stored twice, once in each table.
- After going back to the version before, repeats of events in `raw_events` are
  stored again, in `events`.
