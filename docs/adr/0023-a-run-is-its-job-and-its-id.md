# ADR-0023: A run is its job and its ID

- Status: accepted
- Date: 2026-12-24
- Deciders: aimd54

## Context

ADR-0005 keeps a run by its ID alone, and the run belongs to the job of the
first event that names it. ADR-0004 tells a repeated event by its run,
transition and time. Both take an ID to be unique, which holds only for one
drawn at random. Airflow works its IDs out from a namespace, names and a date,
so anyone who knows those knows the next one. When a second job sent a run
with an ID already recorded:

- its events were refused with 409, and its run was never shown;
- an event with the type and time of a recorded one was answered as a repeat,
  with 200, and lost with nothing to say so;
- a run whose ID another team sent first was that team's, so one sender could
  keep another's runs out.

A run also found its parent by ID, whichever job the parent was in.

## Decision

- A run is identified by its job's namespace and name and its ID. Two jobs may
  each have a run of one ID, and neither changes the other.
- A run event is a repeat when its job, run, transition and time are those of a
  recorded one. This replaces the key in ADR-0004 and ADR-0005.
- A run keeps its parent's ID and its parent's job, both from one event, and is
  below the run that has both. Of two events with one time, the greatest ID,
  then namespace, then name counts. This extends the order in ADR-0018.
- A parent whose job is missing, has no name or could not be recorded keeps
  its ID and leads to no run. The event is stored.
- Intake no longer answers 409, and a run's job no longer depends on arrival.
- In a history, the ID that replaces a hidden run's is made from its job too,
  so two hidden runs of one ID are not shown to share it.

## Alternatives

- **A hash of the three as the key:** a smaller index, but one that cannot be
  read or looked up by hand.
- **The sender in the key:** a job reported by two senders, as when a token's
  subject changes, would have its runs split.
- **A parent without a job found by its ID when only one run has it:** the
  answer would change once a second run arrives, and a sender could again
  stand in for another's run.
- **Only the job added to the deduplication key:** nothing is lost in silence,
  but the second job still cannot record its runs.
- **One migration in place of three:** events would wait while every parent is
  filled in, and not only while the key is built.

## Consequences

- A sender that gives one run to two jobs leaves two runs, one of which may
  stay open. No recorded engine does. All 58 recorded events with a parent, of
  Spark and Airflow, name the job that the parent's own events name.
- Two Airflow instances that share a namespace, a DAG's name and its schedule
  are still one job with one run for both. Each needs a namespace of its own.
- An event recorded before the upgrade and sent again after it is stored a
  second time among the raw events, and changes nothing else.
- A run is looked up by its job and its ID in the index of its key: a parent
  as the first run at or after that key in its order, and the run an event
  changes by a conflict on the key. A comparison for equality leaves Postgres
  free to read every run of the job, which it was seen to do. The runs below
  one are found by its ID and job together in a hash index, since those of
  one ID may be many.
- A parent recorded before the upgrade, whose own run is not recorded when the
  key is built, keeps its ID without a job. It leads to no run, even once that
  run arrives, unless a later event of the run below names the parent's job.
- The upgrade has three migrations: two columns, then their values for the
  runs already recorded, then the key. Measured with eight senders posting to
  an `intake` of the version before, nine runs in ten with a parent:

  | 5,000 jobs with | 450,000 runs | 1,000,000 runs |
  |---|---:|---:|
  | Columns | 0.04 s | 0.04 s |
  | Values | 7.8 s | 16.3 s |
  | Key, no run recorded meanwhile | 1.3 s | 2.7 s |
  | `runs`, before and after | 64, 129 MB | 142, 286 MB |
  | Its key, before and after | 14, 21 MB | 30, 47 MB |

- While the values are filled in, an event for a run already filled in waits
  for the rest, and the events of its job behind it. Past 5 seconds they get
  503 with `Retry-After`: 6 events and 17 in the two measurements.
- Once the key has changed, an `intake` of the version before answers 500,
  without `Retry-After`, to every run event, so it must be stopped first. Its
  `web` goes on reading, but cannot start again.
- Going back to the version before is done by hand, and only while no ID has
  two jobs.
- Eight senders posting to `intake` had a median of 731 events a second
  stored, against 739 before, over six alternating rounds that ranged from 715
  to 751.
- Drawing a journey over a year of runs takes longer: a median of 22.8 ms with
  20 jobs, against 17.2 ms before, over eight alternating rounds, and 126 ms
  with 100 jobs, against 102 ms, over four. Part of it is the price of a
  lookup that no recorded run can turn into a read of a whole job.

The measurements were taken on 2026-12-25 with binaries built with Go 1.27.4
on Linux x86_64, against Postgres 18.6 with its default settings in a
container, on a machine shared with other work.
