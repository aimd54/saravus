# ADR-0026: Ready means started, and upgrades go one release at a time

- Status: accepted
- Date: 2026-12-25
- Deciders: aimd54

## Context

`intake` opens its port only once it has reached Postgres and brought the
schema up to date, and its `/readyz` then follows Postgres. In Kubernetes
that makes a database outage worse. A pod started during it exits, and waits
longer before each restart. Once no pod is ready, senders get a refused
connection or a proxy's own error in place of intake's 503 with
`Retry-After`, and Spark and Flink then lose the event at once instead of
sending it again.

The migrator has limits of its own. Both releases use one database during
every upgrade, and a binary refuses any database newer than itself. So a pod
of the old release that restarts midway does not come back, and a rollback
needs a backup. An index on a large table stops events while it is built, and
building it with `CREATE INDEX CONCURRENTLY` is not possible: that waits for
every session that holds a snapshot, which one waiting in `pg_advisory_lock`
does. Postgres then ends one of the two as a deadlock.

## Decision

Starting:

- `intake` listens before it has reached the database, as `web` does since
  ADR-0022, and tries again until the schema is up to date.
- `/readyz` answers 503 until the role has started, then 200 until the
  process stops, whether or not Postgres answers. `intake` has started once
  the schema is up to date, `web` once it has also loaded its graph.
- Until then an event that would be recorded is answered 503 with
  `Retry-After`. It is checked first, so one that would be refused still is.
  Such answers have a reason of their own in the metrics, `not_started`.
- What waiting cannot mend ends the process with status 1: a configuration
  or a database URL that cannot be read, a refused password, a schema this
  binary cannot use.

Migrating:

- `schema_migrations` gains `needs`: the lowest migration a binary must know
  to run on a database with this one. A binary runs on a newer database when
  every migration it does not know allows it, and refuses it otherwise.
- Each file after 0010 states what it needs, or the migrator refuses it. The
  files up to 0010, which no release holds, need their own number.
- The migrator adds the column itself, since it reads the table before it
  applies anything. A row written before then has no value, which reads as its
  own number: the strict answer, and the one the old binary gave.
- A minor release adds to the schema, and the next one removes what is no
  longer used. One minor release back therefore runs on the schema of the
  next, and upgrades go one minor release at a time.
- A migration locks at most one table that was there before it, since an event
  holds rows of several. A test applies each file to Postgres and reads the
  locks it took. An event that Postgres ends to undo a deadlock is tried
  again.
- A file can be marked to run outside a transaction. It then holds one
  `CREATE INDEX CONCURRENTLY` and nothing else. Before a new try the migrator
  drops the invalid index that a failed one left, and keeps a valid one,
  which Postgres finished after the process had died.
- A process that waits to migrate asks for the lock with
  `pg_try_advisory_lock` every 250 ms, and holds no snapshot in between.

This replaces in part:

- ADR-0005: each migration in its own transaction, the wait in
  `pg_advisory_lock`, and the refusal of every newer database.
- ADR-0008: `/readyz` answering 503 while the store cannot be reached. Its
  answers for journeys, and intake's for events, stand.
- ADR-0022: that a monitor of Postgres watches `intake`'s `/readyz`. The
  measure `saravus_store_reachable` and its alert, of ADR-0025, tell of an
  outage.

## Alternatives

- **`/readyz` following Postgres in `intake`:** takes every pod out of its
  Service at once, for a cause that no other pod can make up for.
- **Refusing connections until started:** a refused connection loses an
  event that a 503 would have had sent again.
- **Refusing every newer database, and restoring a backup to go back:** loses
  the events recorded since the backup.
- **Down migrations:** they run when something is already wrong, are rarely
  tested, and drop what the newer release recorded.
- **A version of the schema apart from the migrations' numbers:** a second
  number to keep in step with the first.
- **Finding the locked tables by reading the SQL:** misses what a statement
  locks without naming it, such as the other table of a foreign key.

## Consequences

- A pod that alone cannot reach Postgres keeps getting its share of events,
  and answers 503 to them. The alert on `saravus_store_reachable` names it.
- A database whose address is wrong looks like one that is away: the process
  waits, not ready, and says so in its log.
- Without `--metrics-addr`, no probe tells of an outage of Postgres.
- Going back over a migration that does not allow it still needs a backup.
  Whether a file states its needs rightly is for its author to know: nothing
  here runs the release before on the new schema.
- Removing a column or a table waits one release.
- A foreign key between two existing tables cannot be added or dropped under
  the rule of one table: each locks both.
- Every process waits for one that builds an index, for as long as that
  takes, before it is ready. Processes already started are not concerned.
- An index cannot be built this way on a partitioned table, which `changes`
  is.
