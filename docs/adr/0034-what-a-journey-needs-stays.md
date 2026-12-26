# ADR-0034: What a journey needs stays, however old

- Status: accepted
- Date: 2026-12-26
- Deciders: aimd54

## Context

`intake` deletes what is older than a limit: raw events after 14 days, and
runs, edges, jobs and datasets after a year. Age alone is a poor reason. A
job's state is read from its last runs, whenever those were:

- A stream names its datasets when it starts, and may then send nothing for as
  long as it runs. After a year its edges were deleted, and then the job,
  while it ran.
- A rhythm takes at least 5 runs. With a limit of 7 days, a daily job that
  stopped was no longer late after 3 days but unknown, and gone after 9. A
  weekly job was always unknown, and one that runs every 30 days was absent
  for 23 of them.
- A run takes its schedule, and its reason for failing, from the runs above
  it, up to 10 levels. Without them a weekly task of an hourly DAG had no
  rhythm.
- The first event of a job fixes its team. Once the job is deleted, another
  team can take its name.

## Decision

Each kind of data has a limit of its own: raw events, runs, and hops, which are
jobs, datasets and edges. What follows holds whatever the limits are.

A run is deleted when all of this is true:

- It started and ended before the limit.
- It is not among the 84 newest of its job. `web` judges a job by its 42 newest
  outermost runs, and reads twice as many because some are parts of others.
  Both numbers are in `internal/store`, for the readers and for `Prune`.
- No recorded run names it as its parent.

Deleting a run may free the one above it, so a pass goes on with the jobs of
the parents until it deletes nothing.

An edge, a job or a dataset is deleted when no event has named it since the
limit, unless it belongs to a stream whose newest run has no end. A job takes
the runs it still has with it.

The limit for hops is 400 days, so that a yearly job stays between two runs.

This extends ADR-0005. The list of changes of ADR-0021 still names each hop
that something was deleted of. A deleted run has no run below it, so its job is
noted once for each transaction, and not each run.

## Alternatives

- **Limits alone:** each of them would have to be longer than the slowest job
  needs, for the runs of every job. A year of runs was kept for the sake of
  jobs that run once a month.
- **A number of runs for each job, without a limit:** the history page shows
  up to 500 runs, and a job that runs every minute makes that many in 9 hours.
- **The number of runs as a setting:** fewer than `web` reads would change
  states, and more is what the limit is for.
- **Deleting a stream after the limit even without an end:** nothing tells a
  stream that has died from one that sends nothing. A journey would lose a
  healthy one.
- **Counting only outermost runs among the 84:** each pass would have to climb
  from every run it looks at.

## Consequences

- A limit changes how far back the history page goes, and no state. A test
  prunes over a year of jobs of every rhythm down to 7 days of runs, and
  expects each to be drawn as from a store that was never pruned.
- A stream that died without saying so stays on its journey, "started, with no
  end recorded", until a run of the same name replaces it.
- A job that is no longer run is listed for 400 days, and keeps its name.
- Each job costs up to 84 runs of disk for good, about 35 kB with its indexes.
- A run that starts and never ends is deleted like any other once 84 newer
  ones have started.
- A job whose runs have many parts of the same name can have fewer than 5
  outermost ones among 84. If it also runs less often than the limit allows
  for, its rhythm is unknown.
- Runs that name each other as parents in a circle, which no engine does, stay
  until their job goes.
