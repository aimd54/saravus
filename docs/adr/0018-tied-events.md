# ADR-0018: Events with one time are settled by what they say

- Status: accepted
- Date: 2026-12-23
- Deciders: aimd54

## Context

ADR-0005 has recording follow event time, so that the same events give
the same rows in any order. Event time does not decide between two
events that carry the same time and disagree, on a dataset's team or a
run's parent for example. Arrival decided: the last event won, or the
first for a run's end, so a replay in another order could leave other
rows.

## Decision

Events with one time are ordered by their content, in both stores:

- a FAIL counts over an ABORT, and either over a COMPLETE;
- a dataset's team counts over `unowned`;
- any value counts over an absent one;
- otherwise the greatest value counts, text in byte order whatever the
  database's collation.

Values that belong together are compared together and come from one
event: a dataset's team and topic, a job's kind and integration, a run's
outcome, error and rows. This extends ADR-0005 and ADR-0010.

## Alternatives

- **The order of arrival, kept as a sequence number:** a replay gives
  events new numbers, so the rows would still depend on it.
- **Refusing the second event:** which one is refused depends on
  arrival, and the sender has no way to correct it.
- **Comparing the events' bytes:** one rule for every field, but it could
  put `unowned` over a team, and each row would need the bytes of the
  event it came from.

## Consequences

- The greatest value is arbitrary: it makes the rows repeatable, not
  more likely to be right.
- Three things still depend on arrival. A job's team (ADR-0006) and a
  run's job are fixed by the first event recorded. Of two events with one
  deduplication key, only the first is recorded, so two events of one
  type for one run at one time are not compared.
- Rows recorded before this change are not rewritten.
- A new recorded field needs a place in this order, and a case in the
  contract suite, which records tied events in every order.
