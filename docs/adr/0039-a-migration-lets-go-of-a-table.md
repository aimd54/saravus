# ADR-0039: A migration lets go of a table it cannot have

- Status: accepted
- Date: 2026-12-27
- Deciders: aimd54

## Context

Migration 12 drops the table `events`, as ADR-0035 announced: 0.1.0 writes raw
events to `raw_events`, and only reads the table before for repeats. By the rule
of ADR-0026, 0.1.0 has to run beside the version that drops it.

It does. But the migration needs the whole table for an instant, and 0.1.0
reads the table for each group of events. When another session holds it, such as
`pg_dump` during a backup, the migration waits, every reader that comes later
waits behind it, and no event is saved until the dump is over. In a trial with a
table held for 12 seconds, 32 events were answered 503. A dump of a large store
takes longer.

ADR-0026 also notes that nothing runs the release before on the new schema.

## Decision

This extends ADR-0026.

- A migration in a transaction waits for a lock for a second at most. Then it
  is undone, and the process tries again after 1, 2, 4, 8 and then every 10
  seconds. It is not ready meanwhile, and its log says why.
- Migration 12 needs 11: a binary that knows migration 11 runs on it.
- `make chart-e2e` installs the last release of the minor version before, by the
  digest in `hack/chart/pins.env`, and upgrades from it while events flow.

## Alternatives

- **Waiting for as long as it takes:** simple, and stops events for as long.
- **Asking for no backup during an upgrade:** the guide says to finish it
  first, but a scheduled one can start at any time.
- **Ending the sessions that hold the table:** breaks a backup.
- **Emptying the table and leaving it:** keeps a lookup in each save, for a
  table that nothing writes to.

## Consequences

- Events wait for up to a second at each try, rather than for the whole dump.
  In the same trial 14,496 events were sent and all were stored, the slowest
  after 1.0 seconds, and the new process was ready after 19 seconds.
- While something holds the table all the time, the new version never gets
  ready. The old pods go on serving, and the log names the migration.
- A table that is rewritten or read whole by a migration is still held for as
  long as that takes. The limit is on the wait alone.
- Raw events that a build from before 0.1.0 recorded go with the table. No
  release wrote there, and no journey is drawn from them.
- The digest of the release before has to be moved with each minor version.

The trials ran on 2026-12-27 on Linux x86_64 with the published binary of 0.1.0
beside a build of this version, against Postgres 18.6 in a container.
