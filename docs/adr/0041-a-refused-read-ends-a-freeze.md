# ADR-0041: A refused read ends a freeze

- Status: accepted
- Date: 2026-12-28
- Deciders: aimd54

## Context

A frozen journey ends its freeze when the latest one lacks a hop or a part of a
card that it shows. A live read that is refused (ADR-0016) leaves the hop
`unknown` with the reason, and usually takes its figure away, which ended the
freeze. Sometimes something else takes the value's place: a number reads
"unavailable", or the runs give another figure. The frozen view then kept what
the person may no longer read. A read that failed in an outage could end a
freeze as well, with nothing withdrawn.

The page could tell the two apart only by the words of the reason.

## Decision

This extends ADR-0003 and ADR-0016.

- A card's detail has a `noAnswer` that lists its live reads without an answer.
  Each entry names the read, `checkpoints`, `alerts`, `lag` or `catalog`, and
  says whether it was `refused`. A number whose read has no answer is `refused`
  or `failed`.
- A read is refused when the metrics API or the catalog answers 401 or 403, or
  when the provider refuses to exchange the person's token: any 4xx but 408 and
  429. Without a login the same holds for the token of `web`, for everyone.
  Every other error is a failure, a timeout and a 5xx among them. An answer
  with no series, a table that the catalog does not have and an API with no
  audience are neither, and are not marked.
- A refused read is marked whatever decides the state of the hop, so also where
  the card's words do not mention it: a table that its runs judge, or alerts
  beside a failed run. A failed one is marked on a table, and on a stream or a
  topic when a read without an answer is the reason given.
- A freeze ends when a read is refused that had an answer, or was not marked,
  when the view was frozen, and the page says so. A figure that goes because
  its read failed no longer ends it.
- Only hops and names that the viewer sees are marked. A box has no marks, and
  the lag of a job that the viewer may not see is not marked: the reason says
  only that there was no answer.
- They are sent to a client that adds `marks=1` to the address of a journey or
  of its stream. A page opened before an upgrade refuses a field it does not
  know.

## Alternatives

- **Keeping the value until the view is resumed:** the person could read it
  when the view was frozen. But a freeze already ends for a hop or a part that
  is withdrawn, and a value is no different.
- **Ending the freeze whenever a live value has no answer:** no new field, and
  each outage would end the freezes of the people looking into it.
- **Reading the words of the reason in the page:** a change of wording would
  silently keep what should go.

## Consequences

- A viewer can tell that a read made with their token, or with that of `web`,
  was refused for a hop they see, though its card does not say so.
- A credential of `web` that expires ends the freezes that show live values.
- The page does not know which answers the frozen card used. A refusal ends the
  freeze even when the runs alone gave what is shown.
- The lag of a topic that is missing because of a job the viewer may not see
  still ends a freeze, whatever the cause. When a lag the viewer may see fails
  first, the freeze goes on until that failure is over.
- Alerts that fail beside a failed run or a late checkpoint are not marked. If
  they are refused later, a view frozen in between ends its freeze.
- During an upgrade, a new page that reaches an older server gets no marks and
  ends a freeze only for what is missing. An older page sees no difference.
