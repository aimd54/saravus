# ADR-0025: Metrics on an address of their own, naming nobody

- Status: accepted
- Date: 2026-12-25
- Deciders: aimd54

## Context

An operator has to see that events are being recorded, that journeys are
drawn in time and that Postgres answers. The logs hold it one line at a
time, and `/readyz` gives one bit. Prometheus is what people who run a
lakehouse on Kubernetes most often have.

Two things stand in the way of a plain metrics page. The ports of `intake`
and `web` face engines and people, and Prometheus sends no login by default.
And ADR-0015 hides other teams' hops from a viewer, while whoever reads a
metrics page, or the Prometheus behind it, sees all of it.

## Decision

- `intake`, `web` and `relay` serve metrics in Prometheus' format, at
  `/metrics` on the address given with `--metrics-addr`. It is off by
  default. The role's own address never serves the page, and the metrics
  address serves nothing else.
- Nothing in saravus protects the page. The network does: the address is
  apart so that a NetworkPolicy, or a loopback address, can keep it from
  everyone but Prometheus.
- Every label's values come from a list fixed in the code. No team, job,
  dataset, sender, person, issuer or ID is a label or a value. A test lists
  every series a role can have, and another looks in the pages for the names
  of what was just recorded and drawn.
- A question for a hop that does not exist, or is hidden from who asks, is
  in no measure of `web`'s drawings or streams: its time could tell the two
  apart. A stream is counted once its journey is shown.
- The metrics address takes few connections, answers few requests at once,
  and closes a connection that stays silent, so that it cannot use up the
  files the role's own address needs.
- The page is served before the role is ready, and `saravus_started` says
  whether it is. A role that waits for the schema, or `web` while it loads its
  graph for the first time, can then be told from one that works.
- An event is counted by how it was answered, with a reason that stands for
  intake's own refusal, never for the text sent back.
- Each process pings Postgres every 10 seconds and says whether it answered,
  apart from `/readyz`. An alert on it holds whatever readiness means.
- `web` says how its graph stands: the time it is level with, how often it was
  loaded whole and how long that took last, and how many hops cannot be read.
  The goroutine that keeps the graph leaves these figures for the page to
  pick up, so neither waits for the other.
- The relay's metrics address may be one that other machines reach, unlike
  its own, since it takes nothing in.
- The library is `client_golang`, with its collector for the process and
  without the one for the Go runtime.
- Alert rules are a file in the repository, `alerts/saravus.rules.yaml`,
  tested with `promtool`. Each alert has a first action in
  `docs/metrics.md`.

## Alternatives

- **`/metrics` on the main port:** one port less to open, and everyone who
  can open the interface or send an event could read it.
- **A login or a token for the page:** one more secret on both sides, for a
  page that names nobody.
- **The team or the sender as a label:** an alert could then say which
  sender fell silent. It would also show each team's activity to everyone
  with access to Prometheus, and the number of series would grow with the
  platform.
- **Writing the text format by hand:** no library, and histograms,
  escaping and the process's figures to maintain here.
- **OpenTelemetry:** traces too, with a collector to run and more modules.
- **How many hops wait to be read:** would say why a graph falls behind. It
  would also say, on a quiet installation, how many hops one event touched,
  those of other teams included.
- **Pinging Postgres when Prometheus asks:** a scrape would wait for the
  database, and fail exactly when it is away.

## Consequences

- An alert says that events are refused or that none arrive, not whose.
  Intake's log names the sender. One sender that falls silent among others
  raises no alert.
- The page still tells how busy saravus is as a whole. On a quiet
  installation, reading it often gives the instant of an event and the
  length of a drawing.
- `web`'s memory, and how long a load takes, follow the number of hops of all
  teams together. A reader can estimate that number, and see it grow.
- The count of hops that cannot be read says that some exist, of any team. It
  names none, and it does not depend on what anybody asks, since the graph is
  read whether or not somebody looks. A question for a hidden hop therefore
  does not move it.
- A question for a hidden hop still moves what is measured beneath the
  drawing: the process's CPU time and memory. It is answered from the graph
  and does not reach Postgres. Someone who may ask and also read the page at
  will could time such a question. Only the network keeps the two apart.
- The binary grows by 2.6 MB, from 18,190,496 to 20,795,552 bytes, built for
  linux/amd64 with Go 1.27.4, `-trimpath` and `-ldflags '-s -w'`, without the
  interface, on 2026-12-25. Nine more modules are linked, under the Apache,
  MIT and BSD licences; `NOTICE` gains the four that ship one.
- An event costs one more allocation, and its cost in time is lost in the
  noise. `BenchmarkEvent`, which leaves out the network, the token's check
  and the store, took a median of 173 microseconds without metrics and 172
  with them, over ten alternating rounds on a shared machine on 2026-12-25.
  The difference in one round went from 33 less to 25 more.
- A label or a reason added later has to be added to the tests' list, and an
  alert needs a test and a heading in the guide.
- Without `--metrics-addr` nothing is wrapped, counted or pinged.
