# ADR-0028: Intake saves events in groups

- Status: accepted
- Date: 2026-12-25
- Deciders: aimd54

## Context

ADR-0005 applies each event in a transaction of its own, and a transaction
ends when it has reached the disk. Events that change one row, such as those of
many runs of one job, are therefore saved one disk flush after the other,
however many arrive. ADR-0027 took that wait away from datasets, and not from
jobs and edges, nor from the first event of a minute.

A sender must still be told `stored` only once its event is durable.

## Decision

- Handlers give their event to a recorder and wait. Four workers each save
  whatever waits for them, up to 500 events, in one transaction, and each
  sender is answered after the commit. Nothing waits for a group to fill.
- A job's events always go to the same worker, chosen by a hash of its name,
  and those of a dataset without a job by the dataset's. One job's events are
  saved in the order they came, and its runs do not wait for each other.
- A transaction reads which events are recorded and who owns their jobs,
  decides each event in turn, folds the accepted ones into one row for each
  dataset, job, edge and run, and writes each table with one statement. The
  fold is the code of the memory store.
- Each statement sorts what it writes, after its filter, so that two
  transactions take their locks in one order whatever the planner does.
- An event refused for its job's owner, or for what it holds, fails alone. When
  Postgres refuses a value, the group is saved in halves, and so on down to
  that event.
- When a key was recorded or a job taken by another transaction since they
  were read, the group is decided again.
- The events that wait or are being saved may hold 64 MB. Past that intake
  answers 503 with `Retry-After` at once, and it does so too for an event not
  saved within 5 seconds. One that was still waiting is then dropped.
- An event is saved even if its sender has hung up.
- When asked to stop, intake saves what waits before it ends.
- What both stores guarantee, for one event or for many: the rows follow from
  the set of events, and not from their order, their grouping or repeats,
  except a job's team and sender, which follow the order of that job's events.
  An event is applied whole or not at all, and changes no other event's
  outcome.

This replaces "each event is applied in one transaction" in ADR-0005. The rest
of that record stands. The list of changes (ADR-0021) needs nothing new: a group
is one transaction in it, whatever it holds, and is read once it has committed.

## Alternatives

- **Waiting some milliseconds for a group to fill:** a lone sender would pay for
  it, and under load events already wait while the group before them is
  saved.
- **One worker:** a slow group would hold up every job.
- **Any free worker for any event:** two workers would wait for each other on
  the rows of a busy job.
- **`synchronous_commit = off`:** a crash would lose events whose senders were
  told that they are stored.
- **Answering before the commit:** the same.
- **A savepoint for each event:** one round trip an event, which is what
  grouping saves.

## Consequences

- Events a second, and the milliseconds half and 99 in 100 of them took, with
  one transaction an event and with groups:

  | Load | Senders | One an event | Groups |
  |---|---|---|---|
  | Store, no row shared | 1 | 140 (6.3, 15) | 150 (6.1, 12) |
  | Store, no row shared | 32 | 1,900 (16, 25) | 1,450 (21, 28) |
  | Store, one job | 32 | 150 (159, 675) | 1,900 (16, 29) |
  | Store, one job | 256 | 150 (1,570, 2,160) | 7,000 (36, 59) |
  | HTTP, one job | 256 | 150 (1,630, 2,330) | 3,400 (75, 118) |
  | HTTP, runs of 2,000 jobs | 32 | 1,250 (23, 42) | 1,300 (23, 49) |
  | HTTP, runs of 2,000 jobs | 256 | 1,400 (177, 255) | 3,800 (60, 199) |

  Both have the change of ADR-0027. These are medians of five rounds of 3
  seconds that alternated the two builds, on 2026-12-25, against Postgres 18.6
  in a container on the same machine, with Go 1.27.4, `CGO_ENABLED=0` and
  `-trimpath`. Single rounds were up to a sixth away from the median.
- A few dozen senders whose events share no row are served about a quarter
  slower at the store than with a transaction each: four workers commit where 32
  connections did.
- A commit that fails, or whose answer is lost, fails every event of its
  group: each sender gets a 503, and one that sends again is told `duplicate`
  if the event was saved after all.
- One event that Postgres refuses costs a group of 500 about 18 transactions.
  Intake checks what it can before, so this should be rare.
- Each `intake` saves over four connections at most, whatever the size of its
  pool.
- The measure `saravus_store_record_duration_seconds` counts each event once,
  with its wait. A new reason, `queue_full`, tells a full queue from a store
  that cannot be reached.
- The rules for merging exist in Go and in SQL. The contract suite holds the
  two together: it records its events one at a time, in one group and in
  groups cut at random with repeats, and compares random histories with the
  memory store.
