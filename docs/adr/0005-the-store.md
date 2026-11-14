# ADR-0005: The store, in Postgres and in memory

- Status: accepted
- Date: 2026-11-08
- Deciders: aimd54

## Context

Intake records datasets, jobs, the edges between them, runs and recent
raw events; the web role reads them to draw journeys. Two intake
replicas and one web replica share one database. Tests and local work
need the same behaviour without a database.

## Decision

- One `Store` interface, implemented by a Postgres store (pgx, a
  connection pool) and an in-memory store, both held to one contract
  suite.
- Each event is applied in one transaction. Its deduplication key is
  inserted first, so a repeat, even one sent concurrently, changes
  nothing. A job's team is fixed by its first event; an event for that
  job from another team rolls back. Recording follows event time: a run's
  outcome is its latest terminal event's, and "last seen" times only
  grow, so recording the same events again, in any order, gives the same
  rows.
- The transaction ends with `pg_notify`; the web role holds a `LISTEN`
  connection and refreshes open journeys when told.
- Every process migrates at start with saravus's own migrator:
  numbered SQL files embedded in the binary, applied forward only, each
  in its own transaction, all under one session-level
  `pg_advisory_lock`. A database at a newer migration than the binary
  knows is refused.
- Errors that mean the database cannot be reached are reported as one
  "unavailable" error, which intake and the journey API answer with 503.
- The Postgres tests sit behind a `postgres` build tag and run against a
  container pinned by digest, from `make test-postgres`, which `make
  check` includes, and from a service container in CI.

## Alternatives

- goose, whose module requires a driver for every database it supports;
  tern, which brings templating saravus would not use; golang-migrate.
  The migrator saravus needs is a hundred lines.
- testcontainers-go: tests that start their own containers, at the cost
  of a Docker client in the module graph.
- Polling the database for changes: simpler, but a journey would wait for
  the next poll.

## Consequences

- `make check` needs Docker.
- There are no down migrations: a change that must be undone is a new
  migration.
- Queries sort with `COLLATE "C"`, so Postgres and the memory store agree
  on order whatever the database's collation.
