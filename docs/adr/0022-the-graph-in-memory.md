# ADR-0022: The graph is kept in memory

- Status: accepted
- Date: 2026-12-24
- Deciders: aimd54

## Context

Each time `web` draws a journey it reads every recorded hop and edge, and
the newest runs of every job, then learns every job's cadence. The time
follows the size of the store rather than that of the journey, and every
open view pays it, again each second while events are recorded. When
Postgres cannot be reached there is nothing to draw.

ADR-0021 gave the store a list that says which hops changed, whatever the
order of commits, and that says when it cannot tell.

## Decision

- `web` holds every hop and edge in memory, with the facts that a job's
  state follows from: its newest runs, when it is due, when its edges fade.
  Runs themselves are not held. Postgres stays the record, and a history is
  read from it. Who may read which run is decided in the transaction that
  reads the runs, never by the graph.
- The list of changes is read once a second, open journeys or not. The hops
  it names wait in a queue, each once, and are read again from the store: up
  to four reads at once, of 250 jobs each. What a turn reads is applied as
  one change.
- A load reads every hop into a new graph, then those noted meanwhile, once
  each, so that it ends however fast events come. The new graph then takes
  the old one's place at once. It ends too when the list cannot be read
  meanwhile: the graph is then level as of the last read of the list, and
  another load follows for as long as the list fails.
- A load begins at the earliest a minute after the last one ended, and three
  times as long after it as that one took. So whatever makes the list ask for
  loads, they are under way a quarter of the time at most.
- Every minute the owner of every hop is read. A hop held of another owner,
  or that is gone, is hidden from everybody until it is read again. That
  depends neither on the list nor on the reads of the hops.
- Hops whose read failed get at most half of the reads while others wait. One
  that fails on its own three times is set aside, logged as an error, shown
  as it was last read, and tried again later. It is hidden once the owners
  could not be read either for five minutes.
- A state is worked out when a journey is drawn, from the facts and an
  instant. That instant is the time the graph was last level with the store.
  It is the journey's `observedAt`, and it never goes back. What a viewer
  sees through an edge ends when that edge has faded by the clock, whatever
  that instant is.
- Before the metrics API or the catalog is asked about a hop, the store
  confirms that it has the team the graph gives it. If it does not, or
  cannot be read, nothing is asked.
- Every minute a sixtieth of the hops is compared with the store, whether or
  not others wait to be read. One that differs with no change noted for it is
  logged as an error and read again. A part that cannot be read is tried
  again the next minute, and passed over with an error after three times.
- While Postgres cannot be reached, journeys and lists are served as of the
  last level time. The interface says so once that is over five minutes
  before the server's time. Histories answer 503.
- `web` listens before it has reached the database. `/readyz` answers 503
  until the first load is over, and 200 from then on.

This replaces in part:

- ADR-0008: a journey route answers 503 only until the first load, and
  `/readyz` does not follow the store. The rest of that record stands.
- ADR-0012: cadences are learned when a job's runs are read, not at each
  drawing. The rules are the same.
- ADR-0021: the list is read whether or not a journey is open.

## Alternatives

- **A recursive query for each journey:** what a viewer may see would be
  decided in SQL and again in Go, and risk needs everything upstream of the
  hops drawn, not only those within the depth.
- **A cache of drawn journeys:** does not say which of them an event
  changes, and two viewers rarely share one.
- **States stored at each refresh:** a journey could not be judged at an
  earlier instant, which is how a stream tells a recorded change from the
  passing of time without revealing hidden ones.
- **A graph database or a cache server:** one more service to run, and to
  keep level with Postgres.
- **A new copy of the graph for each change, read without a lock:** garbage
  in proportion to the graph each second.
- **`/readyz` following Postgres:** would take away, during an outage, the
  pages that can still be served.

## Consequences

- Drawing no longer grows with the store. Medians of three
  rounds, before and after, for a journey of 21 hops in a graph already
  read, with 42 runs a job:

  | Jobs | Journey before | Journey after | List before | List after |
  |---:|---:|---:|---:|---:|
  | 100 | 1.22 ms | 0.12 ms | 1.27 ms | 0.03 ms |
  | 1,000 | 9.6 ms | 0.10 ms | 9.5 ms | 0.22 ms |
  | 5,000 | 47.9 ms | 0.11 ms | 48.2 ms | 1.62 ms |

  With the reads from Postgres, 100 jobs and a year of runs, a journey took
  118 ms before and 0.15 ms after, and one load took 121 ms. Measured before
  on 2026-12-24 and after on 2026-12-25, on Linux x86_64 with Go 1.27.4,
  `CGO_ENABLED=0` and `-trimpath`, against Postgres 18.6 in a container on the
  same machine.
- Risk still looks at everything upstream, so a journey takes longer where
  most of the graph is upstream of it.
- `web` needs memory in proportion to the hops: 3.4 to 3.8 KB a job on the
  same graphs, its tables, edges and facts included. It holds two graphs
  during a reload.
- `web` is not ready until its first load is over, which takes time in
  proportion to the jobs and four connections to Postgres.
  Jobs whose runs take long to read delay it for everybody. In a simulation
  where such a read took 30 seconds to fail, one job delayed it by about six
  minutes, and many of them by more.
- A journey is a second or two behind the store, and further when many
  changes wait. So are the permissions it is drawn with. How old they can
  get:

  | When | Journeys and lists are drawn with the owners |
  |---|---|
  | in normal use | of a second or two ago, plus the time a change waits in the queue |
  | many changes wait, a load is under way or waits, or the list cannot be read | of up to about a minute ago |
  | hops cannot be read, or a row was changed by hand | of up to about a minute ago |
  | the owners cannot be read, the list and the hops can | of a second or two ago, but not for a row changed by hand |
  | the owners cannot be read, and a load has begun | of when it began, for as long as that lasts: a load needs the owners to end |
  | neither the owners nor some hops can be read | of five minutes ago at most, for those hops; then they are hidden |
  | neither the owners nor the list can be read | of the last time one was, for as long as that lasts |

  A minute counts from the end of the reads under way, a few of them in a
  row. The list of changes may take 30 seconds to read, and any other read 5.

  Access that comes from an edge still ends when the edge fades. A history
  and figures read live are never given out on an old owner.
- `observedAt` is the same for every viewer. It falls behind when many changes
  wait, whoever made them, so it hints at how busy the whole store is. It
  names no team and no hop, and this is accepted.
- The jobs below a changed run are changes too. Past 200,000 runs changed or
  below changed ones, the list says to load everything. A sender that records
  that many runs below one run, and then that run again and again, keeps what
  everybody sees behind by up to about five times what a load takes, or by a
  minute and two loads if that is longer. It cannot make `web` load without
  pause.
- Several reads make up a turn, each at its own moment, so a drawing can
  show one hop of an event and not yet another until the next turn.
- During an outage a journey shows states as they were, and does not call a
  job late whose runs it cannot read. No figure is read live. A monitor of
  Postgres has to watch `intake`'s `/readyz`, not `web`'s.
- A `--refresh` above five minutes lets a quiet view read as old.
- A row changed by hand shows within about an hour, one deleted or given to
  another owner within about a minute, with an error in the log for each hop,
  or when `web` restarts. A minute's part waits for the reads under way, so
  it takes longer when those last over a minute.
- Each `web` process loads and holds a graph of its own.
