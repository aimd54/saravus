# ADR-0038: An open journey is sent as changes

- Status: accepted
- Date: 2026-12-27
- Deciders: aimd54

## Context

A stream sends the whole journey each time (ADR-0003). It does so at every
refresh, 15 seconds apart by default, even when nothing in the journey changed:
the time it was observed at is part of it, and moves. One with hundreds of
readers is hundreds of kilobytes, and ADR-0037 keeps it from being compressed.

A recorded event usually changes a few hops. Between events most hops say the
same, since their evidence is dated when a run ended or a table was written.

## Decision

This extends ADR-0003.

- A client that adds `changes=1` to the address of a stream is sent the whole
  journey once, as a `journey` event, and then `change` events. A change holds
  the time of observation, and each hop and edge that differs from what this
  stream sent last, whole.
- A client that does not ask is sent whole journeys. A page opened before an
  upgrade does not know the new event, and would show old data.
- When a hop or an edge joins, leaves or moves, the whole journey is sent again.
  A change needs no positions and no removals.
- Each change says how many the stream sent before it since the whole journey. A
  page that finds one missing closes the stream and asks for the journey. After
  a drop, the new connection starts with the whole journey.
- The server keeps a hash of each hop and edge for each stream, in place of the
  last document. It compares journeys as the viewer is sent them, after hidden
  hops are taken out and live figures added.
- The page builds the whole journey before anything else in it sees the change.

## Alternatives

- **Sending the fields that changed within a hop:** a few kilobytes less, and a
  merge that has to know which fields may be absent.
- **Telling the page that something changed, for it to ask again:** the whole
  journey for each change.
- **Leaving the time out of the comparison, and sending whole journeys:** quiet
  refreshes would cost nothing, but the page measures relative times against
  that time, and each change would still cost the whole.
- **Resuming after a drop:** the server would keep what clients that left had
  been sent.
- **Rounding the length of each change up:** see the consequences.

## Consequences

- A table with 300 readers and what they write, 601 hops, in bytes of a stream:

  | | Whole journeys | Changes |
  |---|---:|---:|
  | On connect | 497,342 | 497,342 |
  | A refresh in which nothing changed | 497,023 | 92 |
  | One job fails | 497,128 | 5,027 |
  | 240 refreshes, an hour of them | 119,316,120 | 40,687 |

  Measured on 2026-12-27 on Linux x86_64 with Go 1.27.4, `CGO_ENABLED=0` and
  `-trimpath`, with a store in memory and no live figures.
- Figures read live, and a job that is late by a growing time, change at most
  refreshes, and their hops are sent each time.
- The demo dates its evidence at the present, so nearly all its hops differ at
  each refresh, and it gains little.
- TLS hides what a change says and not how long it is, or when it is sent.
  Whoever can watch the network can tell whether anything differed at a refresh
  and about how much text the changed hops hold. With whole journeys they could
  already tell by how much the length grew. They cannot test a guess at a name
  or a message, since nothing is compressed, and a hop hidden from the viewer
  adds nothing. Rounding lengths up would hide how many hops changed only while
  they are few, and never when.
- The journey is still sent twice when a page opens: once for the plain request,
  which reports a missing hop or an ended session, and once by the stream.
