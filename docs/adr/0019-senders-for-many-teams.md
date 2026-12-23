# ADR-0019: Senders that act for many teams, and renewed tokens

- Status: accepted
- Date: 2026-12-23
- Deciders: aimd54

## Context

ADR-0006 asks every sender for a token that renews, and takes a job's
team from it. Some engines do not fit:

- OpenLineage's Java and Python clients have no token provider that reads
  a file, though they load one by class name and ask it on every event.
- Trino's OpenLineage listener takes static headers only and sends while
  the query waits: a 503 with `Retry-After: 30` held a query for 30
  seconds. It names each job after its query, and gives no groups.
- Superset sends no lineage.
- Trino and Superset act for many teams with one identity.
- A detached Flink job sends no end event by default.

## Decision

- **Spark, Flink and Airflow** use token providers kept in this
  repository, one in Java and one in Python, attached to each release.
  Without a readable token they raise an error, so the event is dropped
  and the engine's job carries on.
- **Flink** needs detached job tracking, with checkpoint tracking off.
- **Trino** posts finished queries through its HTTP listener to
  `saravus relay`, which runs beside it, queues them in memory and sends
  OpenLineage events with its own renewed token. Trino must authenticate
  its users.
- **Superset** tags each query with its dashboard, and the relay records
  the dashboard as the reader. The tag comes from the browser, so it is a
  label and never gives a team. Untagged reads are not recorded.
- A write from Trino is named after its authenticated user and the
  Airflow task that sent it, or without one after the user and the table
  written.
- A write's team comes from a configured list of users, then from the
  user's groups when they name exactly one team. A dashboard's comes from
  a configured list. Otherwise the job is `unowned`.
- Intake's configuration lists the workloads that may state a job's team,
  and the job namespaces each may use. No other sender may state a team
  or write to those namespaces.
- An `unowned` job gains a team once, only through the sender that
  recorded it, and keeps it when that sender later names none. This
  extends "a job's team is fixed by its first event" in ADR-0006; the
  rest of that record stands.

## Alternatives

- **Trino's OpenLineage listener in front of the relay:** less code, but
  queries wait on it, and without groups most people's queries would have
  no team.
- **A Trino plugin:** full control, in Java code tied to Trino's
  releases.
- **Superset sending its own events:** covers other databases, but needs
  the tables read out of the SQL, does not see failures, and an error in
  its hooks fails the person's request.
- **Refusing a job without a proven team:** leaves gaps in journeys.
- **The team of the table written:** a guess, wrong when one team writes
  to another's table.
- **The team in the job's name:** a job would become another one when it
  gains a team.
- **A queue on disk:** survives a restart, and needs a volume beside
  Trino.

## Consequences

- A listed sender is trusted with the teams it names. The list is short
  and bounded by namespace.
- Events are lost while the relay is down, and a query appears only once
  it has finished.
- The relay follows Trino's own event format, so an upgrade of Trino
  needs new recordings.
- A failed query that names neither a task nor an output is logged and
  not recorded.
- The owner of a table sees that an `unowned` job reads it, not the
  dashboard's name (ADR-0015).
- A job does not follow its user to another team: its later events are
  refused.
- A Flink job whose start time cannot be read has no end event.
