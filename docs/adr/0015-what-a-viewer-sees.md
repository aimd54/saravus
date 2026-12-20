# ADR-0015: What a viewer sees of other teams

- Status: accepted
- Date: 2026-12-20
- Deciders: aimd54

## Context

A journey crosses teams: one team's dashboard reads a table another team
writes. Job names, states and failure reasons are the owning team's
business, while the path should stay readable from end to end.

The store records that a job reads a dataset because its sender said so
(ADR-0006). Any team can send an event claiming to read any table, so
such an edge does not prove access.

## Decision

- A hop owned by one of the viewer's teams is shown in full. Where
  another team's job reads or writes the viewer's dataset, the job is
  called "a job of" its team, without run IDs or failure reasons.
- Another team's dataset that the viewer's jobs read or write shows its
  name and team. A table's state and last write appear only when the
  catalog has answered for it with the viewer's own token; otherwise it
  is `unknown`, with the reason. The other team's runs are never used. A
  topic is judged by the lag of the viewer's own jobs.
- Every other hop is hidden. Hidden hops of one team that are connected
  become one box naming the team, with no state and no count. The path
  continues across it.
- A box counts as one step of depth, its edges are always idle, and its
  ID is keyed with a random value made at start.
- Hops are classed before any text about them is written, and boxes are
  made before risk is marked and the graph is walked. Risk, depth and
  the count of neighbours left out therefore come only from what the
  viewer may see.
- A hidden hop's journey and history answer 404, as for a hop that does
  not exist.
- An admin's graph is not filtered.

## Alternatives

- Trusting the claimed read: it works without a catalog, and a forged
  event would tell any team whether another team's table is late.
- Hiding a dataset until the catalog confirms it: the graph would change
  shape when the catalog is down, and topics could never be shown.
- Filtering the finished answer: names sit inside status text, and risk
  and counts would already include hidden hops.
- Filtering in SQL: the in-memory store would need a second copy of the
  rule.
- Ending the path at the first hidden hop: simpler, and a dashboard would
  lose its sources as soon as another team sits between them.

## Consequences

- Without a catalog, other teams' tables stay `unknown`.
- A team is not told that a hidden job upstream failed. Its own table
  turns late once its write is overdue.
- A box says that the path goes through a team, not that a given input
  feeds a given output. It also tells viewers which teams sit along a
  path, including teams they do not work with.
- A table with no known writer needs its cadence learned from its
  snapshots, which the health rules do today only for streams.
