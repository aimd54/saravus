# ADR-0037: Journeys are not compressed

- Status: accepted
- Date: 2026-12-26
- Deciders: aimd54

## Context

A journey is sent whole each time it changes (ADR-0003), and one with
hundreds of readers is several hundred kilobytes of JSON. The same few words
come back in every hop, so gzip makes it about ten times smaller.

TLS hides what an answer says and not how long it is. The length of a
compressed answer also depends on how much its parts repeat each other. When
text that somebody else chose is compressed together with text they may not
read, the length can tell them whether the two are alike. Attacks on
compressed web pages, such as BREACH, rest on this.

Journeys bring the two together. Senders choose the names and the error
messages they record, and a job may name any table as one it writes
(ADR-0006). An admin, or somebody in several teams, is then sent text of one
team beside the failure reasons of another, which ADR-0015 keeps from the
first. Recorded events also decide when an open journey is sent again.

Measured on journeys drawn by the server's own code, the compressed length
did tell a right guess about another team's failure reason from a wrong one.
The plain length did not.

## Decision

- `web` compresses no answer under `/api/`: no journey, no stream, no list
  and no history.
- The documentation asks for the same of a proxy or a gateway in front of it.
- The interface's files are the same for everybody and hold nothing recorded.
  Compressing them tells nothing.

## Alternatives

- **Compressing each event of a stream by itself:** keeps one event from
  telling about another. Each event is a whole journey, so both kinds of text
  are still in it.
- **Padding the compressed answer:** rounding the length up hides less than it
  seems, since senders also influence how close it is to the next step.
  Measured, a difference was left. A random length averages out when a journey
  is sent many times.
- **Compressing only for some viewers,** those who are in one team and have no
  other team's box open: what they are sent holds little that other teams
  choose. Error messages can still quote another team's data, admins gain
  nothing, and each later change to what a viewer sees would have to keep the
  rule true.
- **Refusing requests that other sites start:** cookies already keep most of
  them out, and no such request is needed here.

## Consequences

- A journey of 602 hops, one table with 300 readers and what they write, is
  465,241 bytes of JSON, where gzip would make 46,153. Measured on 2026-12-26
  on Linux x86_64 with Go 1.27.4 and gzip's default level.
- An open journey costs that much for each change it shows. In the same
  journey, one event changed 2 hops, whose JSON is 1,200 bytes. Sending only
  what changed is the way considered to send less. The size of a change says
  something too, and has to be looked at before that is decided.
- The length of a plain answer is still visible to whoever can watch the
  network: it tells about how much a journey holds.
- A proxy in front can still compress what `web` sends plain. Whoever runs one
  has to set it.
