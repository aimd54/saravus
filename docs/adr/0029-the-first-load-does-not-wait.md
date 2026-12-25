# ADR-0029: The first load does not wait for hops that cannot be read

- Status: accepted
- Date: 2026-12-25
- Deciders: aimd54

## Context

ADR-0022 has `web` answer 503 until its first load has read every hop. A job
whose runs cannot be read is set aside only after a portion of 250 jobs has
been halved down to it and it has failed three times alone. Each of those
reads can take all the time a read is given, so one such job delays everybody
by minutes, and several by more.

A hop that a later load cannot read is shown as it was last read. At the first
load there is no last time. Leaving the hop out would cut the path through it
without a word, and saying to a viewer that something is missing near them
could reveal a hop, or a team, that ADR-0015 hides.

What takes long to read is a job's runs. Its row and its edges are a few
lookups, and the list of owners names every hop with its team in one read.

## Decision

This extends ADR-0022, and replaces in it that the first load ends only once
every hop is read or set aside.

- Turns with a read that failed hold back the first load for 40 seconds in
  all. No read of that load is given longer than what is left of them. A read
  that fails because Postgres went away counts too, but the load ends only
  once the owners of all hops can be read.
- Then, for 15 seconds at most, the hops not read yet are read without their
  runs, and the graph is served. They stay in the queue and are read as any
  other.
- A hop that can be read does not wait for those that cannot. A portion with a
  read that failed is cut in four, and each part is given 20 milliseconds a hop,
  250 at least and never over the 5 seconds of any read. As many are read in one
  turn as fit in the time of four whole ones. A hop that failed on its own is
  read again, for 5 seconds, once no portion is left to cut. This holds for
  every read, not only those of the first load.
- The first load begins with every hop held by its name and its team alone, so
  that one whose row cannot be read either is still joined to its neighbours.
- What a viewer sees follows from the team and the edges, by the rule of
  ADR-0015. A job not read yet is a hop, a part of a box or nothing, as it
  would be once read. Nobody is told of a hop, a team or a count for the reason
  that it was not read.
- A job shown so is `unknown`, because its runs have not been read yet. A
  table is `unknown` for the same reason when such a job writes it, unless a
  job that reports the rows it writes makes it late. To the owner of the table
  a job of another team is "a job of" that team, as always.
- How long an edge is drawn follows from its job's runs. While those are not
  known, the edge lets nobody see its other end for longer than the shortest
  time that they could give it. Between two hops that a viewer sees anyway it
  stays, however old.
- These hops count in `saravus_web_graph_unread_hops`. The time that journeys
  are drawn as of does not wait for them.

## Alternatives

- **A mark on every journey while any hop is unread:** reveals nothing, and
  says nothing of where. One job that can never be read would leave the mark on
  every journey for good.
- **A mark on the journeys near an unread hop:** precise, and it tells viewers
  that a hidden hop is there.
- **Leaving the hops out, and telling only the log:** the path would end with
  nothing to say why.
- **Setting a job aside after one failure:** a read can fail once because
  Postgres is busy.
- **Five seconds for each part of a portion that failed:** the time to find the
  jobs that cannot be read then grows by 5 seconds for each of them and each
  cut, and the jobs beside them wait as long.
- **Reading each hop's row and edges first, in every load:** the same reads
  twice when nothing is wrong.

## Consequences

- When the limit is reached, jobs read in one portion with one that fails are
  shown as not read yet too, until the portion has been cut often enough. How
  long that takes is bounded by the number of jobs, however many of them cannot
  be read. In a simulation on 3,000 jobs, where a read with a job that cannot be
  read fails after 5 seconds:

  | Jobs that cannot be read | First load longer by | All others read after that |
  |---|---:|---:|
  | 1 | 26 s | at once |
  | 20 | 34 s | 19 s |
  | every second one | 35 s | 4 min 5 s |
  | all but one | 35 s | 2 min 30 s |
  | 20, and their rows neither | 49 s | 19 s |

  With more jobs, and as large a share of them that cannot be read, the last
  column grows in proportion.
- Another team's job that is not read yet, and that last named a viewer's
  table longer ago than an edge is drawn by default, is not drawn as a box
  beside it. A stream that started long ago is such a job. When it writes the
  table, the table says that its runs were not read. When it only reads the
  table nothing is said, since the viewer may no longer be allowed to know.
- The same holds the other way round. While a viewer's own stream is not read
  yet, a table of another team that it last named longer ago than that is not
  drawn beside it, and opening that table answers 404.
- A hop of which only the name is known is labelled `JOB` or `DATASET`, and
  the metrics API and the catalog are not asked about it.
- `/readyz` answers 200 while some states are not known yet.
