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

## Decision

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

This replaces in part:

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

## Consequences

- A pod that alone cannot reach Postgres keeps getting its share of events,
  and answers 503 to them. The alert on `saravus_store_reachable` names it.
- A database whose address is wrong looks like one that is away: the process
  waits, not ready, and says so in its log.
- Without `--metrics-addr`, no probe tells of an outage of Postgres.
