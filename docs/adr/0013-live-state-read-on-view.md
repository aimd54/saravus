# ADR-0013: Live state is read while a journey is viewed

- Status: accepted
- Date: 2026-12-18
- Deciders: aimd54

## Context

Recorded runs cannot say whether a running stream is keeping up, whether
an alert names it, how far behind a topic's readers are, or when a table
was last committed. A Prometheus-compatible metrics API and an Iceberg
REST catalog can. Both are shared services that belong to the platform,
and both expect a credential.

Recorded answers (`internal/fixtures/answers`) showed three things that
shape the reading:

- An empty answer looks the same as a healthy one: a query naming a job
  the way lineage does, where Flink's reporter writes `ingest_orders`
  for `ingest-orders`, answers 200 with no series, as a job with no
  alert firing does.
- A bad or missing token is a 401 with an empty body.
- A table read with `snapshots=refs` comes back in 7.4 KB against
  29.2 KB, and still lists the time of every snapshot.

## Decision

- `web` asks the metrics API and the catalog about the hops on a journey
  each time it draws that journey (`internal/live`), and about nothing
  else. Summaries and history ask nothing. Nothing read is stored.
- The questions about one journey are asked at once, under one deadline:
  the longer of the two clients' timeouts.
- An answer, or a failure, is kept for `--refresh` and shared by every
  view that asks the same question meanwhile. A question in flight is
  waited for and not asked twice. It runs on its own deadline, so a
  viewer who leaves does not cancel it for the others.
- A failed, late or empty answer leaves the hop `unknown` and gives the
  reason. No answer turns a hop that the runs found failed or late into
  `ok`.
- Each client reads its token from a file on every request, the same
  token for every viewer, or sends none.
- Queries are templates in the configuration, with the job's name in
  lineage and in the form Flink's reporter writes it. A dataset finds its
  table through configured patterns, and a dataset none covers is not
  asked.

## Alternatives

- **A poller that reads every hop on a schedule and stores the answers:**
  it would keep a history of live state and could rank summaries by it.
  It also asks about hops nobody watches, needs a table and a leader
  election between replicas, and its own alert for when it stalls.
- **Alerts pushed by a webhook from the alert manager:** they cover
  alerts only, not checkpoints, lag or snapshots.
- **The table's full snapshot list:** four times the bytes for the same
  times.
- **Reading as the person viewing:** each team would see only what its
  own credential allows. It needs a login, which `web` does not have yet.

## Consequences

- While nobody views a journey, the metrics API and the catalog receive
  nothing. While someone does, each question is asked at most once per
  `--refresh`, however many people watch.
- Drawing a journey waits for its answers, at most the longer timeout.
- A summary is ranked by recorded runs alone, so a stream whose alert
  fires ranks as its runs say until its journey is opened.
- A checkpoint that fell late and recovered between two views leaves no
  trace.
- The token is one for every viewer, so `web` stays on loopback, or
  behind a proxy that decides who reaches it, until it has a login.
