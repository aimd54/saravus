# Metrics and alerts

`saravus intake`, `web` and `relay` can each serve measures of themselves
in Prometheus' format. This guide says how to turn that on, what each
measure answers, and what to do when an alert fires.
[ADR-0025](adr/0025-metrics-that-name-nobody.md) gives the reasons.

## Turning them on

Give the role an address of its own for them:

    saravus intake --config /etc/saravus/saravus.yaml --addr 0.0.0.0:8081 --metrics-addr 0.0.0.0:9091

Prometheus then reads `http://<host>:9091/metrics`. Without
`--metrics-addr` nothing is measured and no second port opens. The page is
never served on `--addr`.

**Whoever reaches that address can read the page.** It asks for no login
and is plain HTTP. Keep it from everyone but Prometheus: do not route it
through a gateway, and in Kubernetes let a NetworkPolicy accept only
Prometheus' namespace. The page holds no team, job, dataset, sender, person,
issuer or ID.

It does show activity. On a quiet installation, someone who reads the page
often sees the instant of each event and the length of each drawing. Any
question, even for a hidden hop, moves the process's CPU time and memory.
`web`'s memory, and how long it takes to load the graph, follow the number of
hops of all teams together. An address that answers only Prometheus, read
at its usual interval, shows sums over that interval.

At most 16 connections are open at once and 4 pages made at once. More are
refused, and a connection that sends nothing is closed after 10 seconds, or
after 2 minutes once it has had an answer. Whoever can reach the
address can hold all 16 and so keep Prometheus out, which its own `up`
series then shows. The role goes on working.

`relay` still takes Trino's events on loopback alone. Its metrics address
serves nothing but the page, so it can be one that Prometheus reaches.

## The measures

| Role | Measure | Labels | Answers |
|---|---|---|---|
| all | `saravus_build_info` | `role`, `version`, `commit` | what runs, and which version |
| all | `saravus_started` | none | whether the role has what it needs to work: 0 while it waits for the database's schema, or for `web` until its first load of the graph is over |
| all | `process_*` | none | memory, CPU, open files and start time of the process |
| intake | `saravus_intake_events_total` | `outcome`, `reason` | how many events are recorded, repeated, refused or failed, and why |
| intake | `saravus_store_record_duration_seconds` | none | how long saving one event takes, with its wait for the events before it, failures included |
| intake | `saravus_store_task_runs_total` | `task`, `result` | whether pruning and rotating succeed |
| intake | `saravus_store_task_last_success_timestamp_seconds` | `task` | when each last did; 0 if never since the start |
| intake | `saravus_store_pruned_total` | `data` | how much was removed for being past its limit: rows, and for `events` whole days |
| intake | `saravus_store_retention_seconds` | `data` | how long each kind of data is kept, from the `retention` section; 0 before the first pruning |
| intake | `saravus_store_oldest_event_timestamp_seconds` | none | the day the oldest raw event was received, read after each pruning; 0 without one |
| web | `saravus_web_draw_duration_seconds` | `view` | how long drawing takes |
| web | `saravus_web_draw_failures_total` | `view`, `reason` | what could not be drawn |
| web | `saravus_web_streams` | none | how many live streams are open |
| web | `saravus_web_graph_level_timestamp_seconds` | none | the time journeys and lists are drawn as of; 0 until the first load is over |
| web | `saravus_web_graph_loads_total` | `result` | how often the whole graph was loaded |
| web | `saravus_web_graph_load_duration_seconds` | none | how long the last of these loads took |
| web | `saravus_web_graph_unread_hops` | none | how many hops cannot be read, or were not in time for the first load |
| intake, web | `saravus_store_reachable` | none | whether Postgres answered the last ping, sent every 10 seconds |
| intake, web | `saravus_store_pool_connections` | `state` | connections to Postgres `in_use` and `idle` |
| intake, web | `saravus_store_pool_max_connections` | none | how many may be open |
| intake, web | `saravus_store_pool_wait_seconds_total` | none | time callers spent waiting for a connection |
| relay | `saravus_relay_events_total` | `verdict` | what became of each event Trino sent |
| relay | `saravus_relay_queries_total` | `outcome` | queued queries `sent`, `refused` by intake, or `dropped` |
| relay | `saravus_relay_queue_queries` | none | queries waiting |
| relay | `saravus_relay_queue_max_queries` | none | how many may wait, `relay.queue` |

`view` is `journey`, `list` or `history`. A journey counts once for a
request and once each time an open stream sends it. People who look at the
same thing with the same teams share one drawing, so for some of them its
duration is only the time they waited. A journey that web built and
found unfit to serve counts as a failure. A question for a hop that does not
exist, or that the person may not see, is in no `saravus_web_draw_*` measure and opens no stream.
A drawing fails for the `reason` `store_unreachable`, `not_loaded` before the
first load is over, or `other`. `task` is `prune` or `rotate`, and `data` is
`events`, `runs`, `edges`, `jobs` or `datasets`. With several replicas of intake,
one prunes at a time, and the others count nothing for it. The relay's `verdict` values are the names of its counts on
`GET /status`.

`web` draws from a graph in memory, which it keeps level with Postgres
([ADR-0022](adr/0022-the-graph-in-memory.md)). `time() -
saravus_web_graph_level_timestamp_seconds` is how old that graph is: a second
or two in normal use. It does not count the hops in
`saravus_web_graph_unread_hops`, whose reads failed again and again, or were
not over when the first load had waited long enough
([ADR-0029](adr/0029-the-first-load-does-not-wait.md)). Those are shown as they
were last read, or as not read yet if `web` has not read them since it started,
and are hidden from everybody once the owners could not be read for five
minutes either. Each one set aside is an error in `web`'s log. A load's `result` is `level`, or `behind`
when the list of changes could not be followed meanwhile. One load at start is
normal; more mean that the list asked for them or could not be read.

An event's `outcome` is `stored`, `duplicate`, `refused` or `failed`. The
last two have a `reason`:

| `reason` | Outcome | Meaning |
|---|---|---|
| `store_unreachable` | failed | Postgres cannot be reached, or the event was not saved within 5 seconds |
| `not_started` | failed | intake has not brought the database's schema up to date yet |
| `queue_full` | failed | events come faster than Postgres saves them, and 64 MB of them wait in this `intake` |
| `store_busy` | failed | other transactions, such as pruning, got in the way of the event five times |
| `store_disk_full` | failed | Postgres has no room left on its disk |
| `issuer_unreachable` | failed | the sender's issuer gives no keys |
| `not_stored` | failed | Postgres refused the event for a reason nobody expected; intake's log has it |
| `not_json` | refused | not declared as JSON |
| `no_token`, `bad_token` | refused | no bearer token, or one that is not valid |
| `rate` | refused | the sender is above its rate |
| `team_not_allowed`, `bad_team` | refused | a `Saravus-Team` header from a sender not listed, or that names no team |
| `slow_body`, `unread_body`, `size` | refused | the body came too late, was cut short, or is too large |
| `schema` | refused | not an OpenLineage event |
| `job_namespace`, `job_namespace_kept` | refused | a listed sender outside its job namespaces, or another sender in one of them |
| `no_team`, `not_member` | refused | no pattern gives the sender a team, or the person is not in the job's |
| `job_claimed` | refused | the job belongs to another team or sender |
| `unstorable` | refused | a name or a value cannot be recorded |
| `other` | either | a refusal without a reason of its own |

The measures say that events are refused, not whose. Intake's log names the
sender, for those allowed to read it.

## The alerts

[alerts/saravus.rules.yaml](../alerts/saravus.rules.yaml) is a rule file for
Prometheus:

    rule_files:
      - /etc/prometheus/saravus.rules.yaml

`make alerts-check` checks it with `promtool` and runs its tests. The rules
join the replicas of a role by leaving out the labels `instance` and `pod`.
Change that if your targets have other labels that differ between replicas.
The thresholds are starting points.

In Kubernetes the Helm chart serves the metrics with `metrics.enabled`, lets
Prometheus in with `networkPolicy.metrics.from`, and installs the same rules
for the Prometheus operator with `prometheusRule.enabled`. It leaves out
SaravusRelayDown unless `prometheusRule.without` is emptied.

### SaravusIntakeDown

No intake is scraped. Either none runs, and events are lost once senders
stop retrying, or it runs without `--metrics-addr`, or Prometheus cannot
reach that address.

First: ask intake's `/healthz`. If it answers, look at the scrape's error on
Prometheus' targets page. If not, read the end of intake's log: a wrong
configuration, or a database it cannot migrate, stops it at start.

### SaravusWebDown

The same for `web`. Events are still recorded, and nobody can open the
interface. Remove this rule, or the one above, where Prometheus does not
scrape that role.

First: as for SaravusIntakeDown, with `web`'s `/healthz`.

### SaravusRelayDown

The same for `relay`, beside Trino. Trino tries again for as long as its
listener is set to, then drops the event. Remove this rule where no relay
runs.

First: look at the relay's container in the coordinator's pod, and read the
end of its log.

### SaravusNotStarted

A process has run for 5 minutes and cannot do its work yet. SaravusIntakeDown
and SaravusWebDown stay quiet, since the process is there. Meanwhile
`/readyz` answers 503, and so do intake for every event and `web` for every
journey.

First: if SaravusStoreUnreachable fires for the same instance, begin there.
Then, for `web`, read its log. After `reading every hop of the store` and
without `every hop of the store is read`, it is loading the graph, which takes
time in proportion to the hops: a minute or more on a large platform. Compare
`saravus_web_graph_load_duration_seconds` of another instance, and raise the
rule's `for` if a normal load comes near 5 minutes.

A line `the store cannot be read` during that load gives the error of a read
that failed. A read is given 5 seconds, and `deadline exceeded` most often means
a job whose runs take longer. Such jobs hold back the load for about a minute at
most, however many they are: `web` then logs `some hops could not be read in
time, and are shown as not read yet`, and serves the graph without their runs.
SaravusHopsUnread says how to name them. A load that goes on for longer has many
hops to read, or cannot read the owners of all hops, which it needs to end. Let
it finish, since a restart begins again. Meanwhile look in `pg_stat_activity`
for `web`'s longest query and what it waits for: a lock, the disk, or a plan
that `ANALYZE` on the table `runs` would mend.

Otherwise a migration is under way. One process at a time migrates, and the
others ask every quarter of a second whether it is their turn. This finds the
one that does, and what it waits for:

    SELECT a.pid, a.client_addr, a.state, a.wait_event_type, a.wait_event, a.query
    FROM pg_locks l JOIN pg_stat_activity a USING (pid)
    WHERE l.locktype = 'advisory' AND l.granted AND a.datname = current_database();

It builds an index, or waits for a lock on a table or, before and after an
index built concurrently, for older transactions to end. Let a migration that
makes progress finish.

### SaravusStoreUnreachable

A running `intake` or `web` has had no answer from Postgres for 2 minutes.
Intake answers 503 to every event meanwhile, and events are lost once senders
stop retrying. `web` shows journeys and lists as it last read them, with a
notice after 5 minutes, and no histories. Once started, both stay ready:
`/readyz` does not tell of the outage, and this alert does. Without
`--metrics-addr`, watch Postgres itself, or intake's log for `event not
stored`.

First: see whether every instance is concerned. If all are, look at
Postgres. If one is, look at the network between it and Postgres, and at
`saravus_store_pool_connections`: the ping needs a connection too, so a pool
with every connection in use for 5 seconds looks the same.

### SaravusEventsFailing

Intake answers 5xx to events it had no reason to refuse. The reason says
where to look.

First: for `store_disk_full`, give Postgres more room; events are saved again
at once. For `store_unreachable`, see SaravusStoreUnreachable; for
`not_started`, SaravusNotStarted; for `queue_full`, SaravusEventsSlow. For
`issuer_unreachable`, ask the issuer's key address from intake's network. For
`store_busy` and `not_stored`, read the lines `event not stored` in intake's
log. `store_busy` should be rare: if it lasts, see what else writes to the
database.

### SaravusEventsRefused

Over 5% of events are refused for one reason, for 15 minutes. Most senders
drop a refused event.

First: look for `event refused` and `token refused` in intake's log, which
name the sender where it is known. `schema` or `bad_token` after an engine's
upgrade points to that engine; `rate` to a sender that needs a limit of its
own; `job_claimed` to two teams using one job name.

### SaravusEventsSlow

1 event in 20 takes over a second to save. At 5 seconds intake gives up and
answers 503.

First: look at `saravus_store_pool_connections{state="in_use"}`. Each `intake`
saves events over four connections, whatever the maximum. If four stay in
use, look in Postgres for sessions waiting on a lock or on the disk. A
migration that builds an index makes events wait too.

### SaravusNothingRecorded

Intake runs, and recorded no new event for a day. Repeats do not count. A new
installation fires it until its first event.

First: look at the other outcomes of `saravus_intake_events_total`. If they
stand still too, nothing reaches intake: check the senders' address for it
and the network between. The alert is about all senders together, so one that
falls silent among others does not fire it.

### SaravusNotPruned

No intake has removed what is past retention for over 3 hours. It is done at
start and every hour, in small steps that each stay done. Nothing is lost, and
the database grows. A pass that has much to remove may itself take hours: the
alert then fires while the database shrinks.

First: read the lines `pruning failed` in intake's log, which say what could
not be removed and why.

### SaravusPastRetention

The oldest raw event is over 2 days past `retention.rawEventsDays`. This looks
at what the store holds, so it fires even if the pruning reports success. It
can fire after the limit was made much shorter, until what is past it has gone.

First: see whether `saravus_store_pruned_total{data="events"}` grows. If it
does not, read the lines about pruning in intake's log, and look in
`pg_stat_activity` for a session that holds a lock on `raw_events`.

### SaravusChangesNotRotated

No intake has looked after the list of changes for over 15 minutes, which it
does every 10 seconds. The list grows, and journeys take longer to follow
events.

First: read the lines `rotating the list of changes failed` in intake's log.
A lock timeout there means that a long transaction reads or writes the list:
find it in `pg_stat_activity`.

### SaravusGraphOld

A `web` has shown a graph over 5 minutes old for 5 minutes. People see
journeys as they were then, with a notice. What they may see follows the
owners of up to about a minute ago while those can be read, and otherwise
those known at that time.

First: look for SaravusStoreUnreachable on the same instance. If Postgres
answers, read `web`'s log. `the store cannot be read` gives the error of a
read that fails. `reading every hop of the store`, again and again, means that
the list of changes cannot be followed: see SaravusChangesNotRotated, and look
for a job with very many runs below it. With neither, more changes arrive than
`web` reads: look at the pool, as for SaravusEventsSlow.

### SaravusHopsUnread

A `web` has been unable to read some hops for 15 minutes, while it reads the
others. Those are shown as they were last read, or as not read yet if `web` has
not read them since it started. Some may be gone from the interface for
everybody, administrators included, once the owners could not be read for five
minutes either. A hop that is missing is then not one that was deleted.

First: read the lines `a hop cannot be read` in `web`'s log, which give each
hop's ID. The interface may not find it, and Postgres does. For a job, whose ID
begins with `j-`:

    SELECT namespace, name, team FROM jobs WHERE 'j-' || left(encode(sha256(
      convert_to(namespace, 'UTF8') || '\x00' || convert_to(name, 'UTF8')), 'hex'), 32) = '<ID>';

For a dataset, read `datasets` and write `d-`. The line `the store cannot be
read` before them gives the error, most often a read that takes over 5
seconds, which also says `the store cannot be reached`. Each minute one of
these hops is tried again, so the alert ends by itself once they can be read.

### SaravusDrawingFails

People get an error in place of a journey, a list or a history. Requests
before the first load are left out: SaravusNotStarted covers a load that does
not end.

First: for `store_unreachable`, see SaravusStoreUnreachable; only histories
are read from Postgres when asked for. For `other`,
read the lines of level `ERROR` in `web`'s log.

### SaravusDrawingSlow

1 journey in 20 takes over 2 seconds to draw. This includes asking the
metrics API and the catalog, each with its own `timeout`.

First: compare with `view="list"`, which asks neither. If the list is fast,
one of the two is slow, or the pool is full: before they are asked, Postgres
confirms each hop's team. If the list is slow too, `web` is short of CPU, since
both are drawn from memory.

### SaravusRelayFilling

Over half of the relay's queue is in use.

First: read the relay's log. `intake not reached` and `intake asked to wait`
say why nothing leaves; if intake answers normally, more queries end than are
sent one at a time.

### SaravusRelayDropping

The relay dropped queries to make room, and their lineage is lost. What it
drops while it stops is in its last log line, since Prometheus rarely reads
the page after that.

First: as for SaravusRelayFilling. A larger `relay.queue` gives more time and
does not make the relay faster; the events waiting may also not pass 64 MiB.
