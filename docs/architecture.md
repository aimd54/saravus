# Architecture

saravus shows the journey of data through a lakehouse, live, from a
dashboard or a table back to its sources. Each hop on that journey shows
its current state and the evidence behind it. This document describes
what exists today: one Go binary beside one Postgres database. The
binary has four serving commands: `intake` receives OpenLineage events
and records them, `web` serves the journey API and the interface over
what was recorded, `demo` serves the same interface over scripted
journeys with no database, and `relay`, beside Trino, sends its finished
queries to intake. A fifth command, `replay`, sends events from files to
intake.

The decisions behind these parts are in [docs/adr](adr/README.md).

## The binary

saravus is one static Go binary, built with CGO disabled, with the built
interface embedded through `go:embed` (`web/embed.go`). `make build`
builds the interface first, then the binary into `bin/`. A binary built
without the interface answers every page with status 503 and a message
saying how to build it.

`make image` puts the binary in an image
([ADR-0024](adr/0024-the-image-and-releases.md)) that has certificate
authorities and no shell, and runs as user 65532. `make image-check` runs
it with a read-only root and no capability, and checks that a named time
zone works from the data embedded in the binary.

Its commands, the first two of which are the roles
[ADR-0001](adr/0001-one-go-binary.md) describes:

- `saravus intake` receives OpenLineage events and records them in
  Postgres.
- `saravus web` serves the interface and the journey API over the
  journeys recorded in Postgres.
- `saravus demo` serves the interface and the API over scripted journeys,
  with no cluster and no database.
- `saravus relay` takes finished queries from Trino's HTTP event listener
  and sends them to intake (see "The Trino relay").
- `saravus replay` sends OpenLineage events from files, or standard
  input, to intake.
- `saravus version` prints the version, commit and build date.

`intake` and `web` read the database URL from `SARAVUS_DATABASE_URL` and
bring the schema up to date. Without a login, `web` shows every
team's names to whoever can reach it, so it listens on loopback by
default, like the other serving commands. Each serving command answers
`GET /healthz` with `ok` while the process runs. `GET /readyz` answers 503
until the role has started, then `ok` until the process stops, whether or
not Postgres answers ([ADR-0026](adr/0026-upgrades-one-release-at-a-time.md)).
`intake` has started once the schema is up to date, and `web` once it has
also read the whole store. `intake` answers 503 there until it has fetched its
issuers' keys too, for 30 seconds at most. `relay` answers both with `ok`, on loopback like
the rest of it.

`intake` and `web` listen before they have reached the database, and try
again until the schema is up to date. Meanwhile `intake` answers 503 with
`Retry-After` to every event it would record. A database they cannot use,
such as one at a newer migration that does not allow them or one that refuses
the password, ends them, and so does a configuration they cannot read. A
database whose address is wrong looks like one that is away, and they wait for
it.

`saravus intake` takes these flags:

| Flag | Default | Meaning |
|---|---|---|
| `--config` | none, required | the configuration file |
| `--addr` | `127.0.0.1:8081` | address to listen on |
| `--metrics-addr` | none | address to serve metrics on (see "Metrics"); without it there are none |

`saravus web` takes these flags:

| Flag | Default | Meaning |
|---|---|---|
| `--config` | none | the configuration file, read for its `health`, `metrics`, `catalog`, `login` and `ownership` sections |
| `--addr` | `127.0.0.1:8080` | address to listen on |
| `--metrics-addr` | none | address to serve metrics on (see "Metrics"); without it there are none |
| `--refresh` | `15s` | how often open views are refreshed when no event arrives; above `5m`, a quiet view says that its data is old |
| `--alive-every` | `10s` | how often a live stream says it is still there |

`saravus relay` takes these flags:

| Flag | Default | Meaning |
|---|---|---|
| `--config` | none, required | the configuration file, read for its `relay` and `ownership` sections |
| `--addr` | `127.0.0.1:8082` | loopback address to listen on; any other is refused |
| `--metrics-addr` | none | address to serve metrics on, loopback or not (see "Metrics"); without it there are none |

`saravus replay` takes these flags, and the files to send as arguments:

| Flag | Default | Meaning |
|---|---|---|
| `--target` | none, required | intake's base URL |
| `--token-file` | none, required | a file holding the sender's token, read again before each event |

`replay` reads `.json` files as one event each and `.ndjson` files as
one event per line, `-` as standard input, and sends them one at a time,
each request waiting at most a minute. It stops at the first event intake
refuses or answers with neither `stored` nor `duplicate`. From a `.log`
file it takes the event that ends a line, as OpenLineage's console
transport writes it, and counts the lines without one; a log with no
event, or with part of one, is refused before any of it is sent. Flink's
JobManager logs only the events that end a run: the SQL client sends
START and logs it elsewhere. Replaying that log therefore restores how
runs ended, not what they read and wrote.

`saravus demo` takes these flags:

| Flag | Default | Meaning |
|---|---|---|
| `--addr` | `127.0.0.1:8080` | address to listen on |
| `--step` | `0` | timeline step to start at: 0 before the nightly run, 1 failed, 2 recovered |
| `--advance` | `true` | move along the timeline, looping |
| `--advance-every` | `4` | refreshes per timeline step |
| `--refresh` | `15s` | how often open views are refreshed |
| `--alive-every` | `10s` | how often a live stream says it is still there |

The demo holds seven scenarios: an incident that fails and recovers on the
timeline, a large journey with long names, a journey of 46 to 50 hops
whose hops change on the timeline, a table with 300 readers, a degraded
journey with missing evidence and a dated known failure, a journey that
crosses a part of another team's and one no team owns, and a table with no
lineage. In the one that changes, step 1 is a release that removes four hops
and adds eight, and step 2 rolls it back. The table with 300 readers is at
`/journey/wr-orders?direction=both&depth=4`, and one of its readers fails at
step 1. The home page leaves those readers out.

The licences of the packages bundled into the interface's scripts and
stylesheet, and of the embedded fonts, are served at `/licenses.md`, a file
written during the interface's build. The build fails when a font's package has no licence
file, and `make embed-check` fails when a font embedded in the binary lacks
its text. That file also holds the GPL, under which saravus uses elkjs
([ADR-0042](adr/0042-the-agpl.md)). `NOTICE` reproduces the NOTICE files of the
Go modules linked into the binary, and names the embedded fonts and elkjs's
source. `LICENSES/go-modules.txt` holds the licences of those modules and of Go.
`hack/gennotice` generates both, and `make notice-check` fails when one no
longer matches the module graph.

## Intake

`saravus intake` takes one OpenLineage event per request at `POST
/api/v1/lineage`, the path OpenLineage's HTTP transport uses by default
([ADR-0004](adr/0004-openlineage-intake.md)). For each request it checks,
in order:

1. the body is declared as `application/json`;
2. a bearer token is present and valid (see "Senders and ownership");
3. the sender is under its rate;
4. a `Saravus-Team` header comes from a sender that may state a team, and
   names one (see "Senders that act for many teams");
5. the body arrives within 30 seconds and within the size limit;
6. the body passes the specification's JSON schema, from spec 2-0-2,
   embedded and compiled at start with formats asserted;
7. the sender may send for the event's job;
8. its names can be recorded: valid UTF-8 without a NUL character, and at
   most 1300 bytes for the namespace and name of a job, or of a dataset
   after its alias. An index entry holds one of each, and Postgres limits
   its length.

`internal/lineage` declares the event envelope itself, field for field
from the schema, and decodes facets with the OpenLineage Go client's
`pkg/facets` types, which import only the standard library. Each facet
is decoded on its own: one of an unexpected shape is dropped and logged,
and the event is kept. A test pins the envelope to the schema, and
another fails if the binary links the client's event or transport
packages. [sending-events.md](sending-events.md) shows an event that a tool
without an integration can send, and a test sends the page's events to intake.

An event is recorded once. Its deduplication key is the job, the run, the
transition and the event time, or for a job or dataset event the job or
dataset and the time; a repeat is answered as a success, unless its
sender may not write to its job, and changes nothing, even when it names
a team for an unowned job. Event time decides, not arrival: every "last seen"
time only grows, so an older event arriving later changes nothing newer,
and replaying events changes nothing already recorded.

Events with the same time that disagree are settled by what they say, so
the order they arrive in does not matter: a FAIL counts over an ABORT,
and either over a COMPLETE; a dataset's team counts over `unowned`; any
value counts over an absent one; and otherwise the greatest value does,
text in byte order. A dataset's team and topic, a job's kind and
integration, a run's outcome, error and rows, and its parent's ID and job
are each taken together from one event. Two things do depend on arrival: a
job's team, with the listed sender that recorded it, is fixed by the first
event recorded, which refuses later events that disagree, and of two events
with one deduplication key only the first is recorded
([ADR-0018](adr/0018-tied-events.md)).

A run is its job and its ID
([ADR-0023](adr/0023-a-run-is-its-job-and-its-id.md)). Engines do not
always draw IDs at random, and two jobs whose events give one ID each have
their own run. A run finds the run above it by the ID and the job its event
names. A parent whose job is missing, has no name or could not be recorded
keeps its ID and leads to no run, and the event is stored.

A run's outcome is its latest FAIL or ABORT, or without one its latest
COMPLETE, since Spark follows a failed write's FAIL with a COMPLETE
([ADR-0010](adr/0010-a-failed-run-stays-failed.md)). An event without a
job type leaves the job's kind and integration as they were: Flink gives
them on START only. The ID the engine gave the run is kept from whichever
event has it, which for Spark is not the COMPLETE; one over 1,000 bytes, or
that holds what Postgres cannot, is left out. A nominal time is kept as the
run's schedule only from Airflow; Trino's is the query's own start and end.

The answers:

| Status | When |
|---|---|
| 200 | stored, `{"status":"stored"}`, or already stored, `{"status":"duplicate"}` |
| 400 | the schema refuses the body, or it cannot be read, or it holds a name or value that cannot be recorded, or a listed sender's `Saravus-Team` does not name one team |
| 401 | the token is missing or invalid |
| 403 | the sender may not send for the job or its job namespace, another team or sender owns the job, or a sender that is not listed sent `Saravus-Team` |
| 408 | the body takes longer than 30 seconds to arrive |
| 413 | the body exceeds `intake.maxEventBytes` |
| 415 | the body is not declared as JSON |
| 429 | the sender is above its rate, with `Retry-After` |
| 500 | the store refused the event for another reason |
| 503 | intake is still starting, or the store or the sender's issuer cannot be reached, or too many events wait, or other transactions kept the event out of the store, or its disk is full, with `Retry-After` |

Every refusal is a JSON object with an `error` message. The rate is a token
bucket per sender (`intake.rate.perSecond` and `burst`, or a listed sender's
own) held in each process, so with two intake replicas a sender may send at
up to twice the configured rate in all. Once an hour, and at start, intake
removes what is past retention, unless another replica is doing it (see "The
store").

## Senders and ownership

Every sender presents a bearer token from a configured issuer, for
saravus's audience ([ADR-0006](adr/0006-senders-and-ownership.md)).
`internal/sender` verifies it offline: the signature against the
issuer's published keys, RS256 or ES256 only, then the issuer, the
audience and the times. Keys are read from a file, or fetched when
`intake` starts and again only when a token names a key not yet known.
The next fetch waits 30 seconds after one that succeeded, and 1, 2, 4,
then 5 seconds after failures in a row
([ADR-0040](adr/0040-keys-before-the-first-event.md)). A token whose key is
already known never waits for a fetch. When an issuer's keys cannot be
fetched, intake answers 503 rather than 401, which OpenLineage's clients
send again after `Retry-After`. They give up within seconds and drop the
event ([senders.md](senders.md) says when).

An issuer that refuses anonymous requests, as a Kubernetes API server does
by default, is sent the token in the sender's `jwksTokenFile`. The setting
requires `jwksURL`, and the token goes to that address alone: discovery is
not used, and a redirect is not followed but counts as a failed fetch. The
file is read before each fetch, so a renewed token is used at once.

| The token file is missing, empty, unreadable, over 64 KiB or not a regular file (a link to one will do) | What happens |
|---|---|
| when intake starts | it exits 1, naming the file |
| later | the fetch fails before any request: a sender whose key is known is still accepted, one whose key is not gets 503, and the log names the file. The next fetch reads it again |

Intake puts the token in no log line, error or answer. A server could
repeat it in an answer that cannot be parsed, so an error from a request
that carried it quotes nothing the server sent: it gives the address and
either the status code or one of a few fixed causes, such as `no answer in
time` or `the answer could not be read`. One case is left: Go's HTTP client
logs what a server sends on a connection before it is asked anything, and a
server that kept the token could send it there.

Engines load the token providers in `senders/`, which read the token from
its file for every event; [senders.md](senders.md) sets them up.

A sender is a workload or a person, by its issuer's `kind`, and
`internal/owner` gives each event a team:

- A workload's token is a Kubernetes ServiceAccount token. Its jobs
  belong to the team its namespace names through the `workloads`
  patterns, whatever the event's own job namespace says.
- A person's job belongs to the team its job namespace names through the
  `personJobs` patterns, and only if one of the person's groups names the
  same team through the `people` patterns; otherwise the event is
  refused.
- A dataset belongs to the team its `namespace/name` names through the
  `datasets` patterns, after its alias is applied. One no pattern names
  is `unowned`.

No pattern can make a job `unowned`: a workload or a person whose pattern
gives that team is refused.

`internal/oidc` holds the checks on a token and the cache of keys, which
logins use too.

### Senders that act for many teams

One workload can send for many teams, as a relay beside Trino does, so
its token does not give a job's team
([ADR-0019](adr/0019-senders-for-many-teams.md)). An issuer's `actsFor`
lists such workloads by ServiceAccount, each with the job namespaces it
may use and, optionally, its own rate. The issuer and the ServiceAccount
together make the sender: the same name under another issuer is not listed.

- A listed sender states the team in the `Saravus-Team` header and is
  trusted with it. The header holds one name of at most 63 letters, digits,
  dots, dashes and underscores, starting with a letter or a digit. An
  empty, repeated or malformed header, or the name `unowned`, is refused
  with 400. Without the header the event names no team, and a job it
  records is `unowned`.
- Any other sender, a person included, gets 403 for sending the header,
  whatever it holds.
- A listed sender writes only to its own job namespaces, compared exactly,
  and no `workloads` pattern may match its own namespace. A dataset event has no
  job, so a listed sender's is refused.
- No other sender may write to a listed job namespace, even one whose team
  the patterns say it is. Each is listed once in the whole file. Dataset
  events from other senders are not concerned: a dataset's namespace is not
  a job's.

`raw_events` and the log lines hold the team each event was sent for, so
`unowned` for an event that named none, even when its job has a team.
`saravus replay` sends no team: a job recorded only by replaying a listed
sender's events is `unowned`.

Finish rolling out an intake that knows `actsFor`, with its configuration,
before starting a sender that states teams: an older intake ignores the
header.

### A job's team

A job's team is fixed by its first event. An event for that job from
another team is refused with 403 and changes nothing, so every edge is a
claim made by the job's own team.

A job can be recorded as `unowned`, which is nobody's team
([ADR-0019](adr/0019-senders-for-many-teams.md)). `jobs` keeps the sender,
issuer and subject, whose event first recorded each job, when it is a
listed one, and only that sender, while still listed, may write to a job
while it is unowned. The first of its events to name a team gives the job
that team for good; its later events may name that team or none. A job
recorded by any other sender, or before senders were kept, has none, and no
sender matches it.

A listed sender whose ServiceAccount or issuer is renamed is another
sender. For a job that has a team it must then state it, and jobs still
unowned refuse it until an administrator hands them over:

    UPDATE jobs SET sender = 'https://k8s.internal system:serviceaccount:trino:saravus-relay'
    WHERE sender = 'https://k8s.internal system:serviceaccount:trino:relay' AND team = 'unowned';

## The Trino relay

`saravus relay` runs beside Trino's coordinator and is the listed sender
for its queries ([ADR-0019](adr/0019-senders-for-many-teams.md)).
[docs/trino.md](trino.md) says how to set it up, and `internal/relay`
holds it.

It takes the HTTP event listener's events at `POST /trino`, reads the
few fields it needs from each, queues what is to be recorded and
answers, so no query waits for intake. Two events are decoded at a time,
each of at most `relay.maxEventBytes`. Whatever reaches the listener is
believed, so the relay refuses to start on an address that is not
loopback, and answers 421 to a request whose `Host` is neither
`localhost` nor a loopback address, which a web page could have sent.
Events that say a query was created are ignored. A query's ID is
remembered for the next 65 536 recorded queries, so an event Trino sends
again is recorded once.

### What it records

| Query | Recorded as |
|---|---|
| `INSERT`, `CREATE TABLE AS`, `MERGE`, `UPDATE`, `DELETE`, refreshing a materialized view | a run of the write's job |
| `CREATE TABLE`, `CREATE VIEW`, `DROP`, `ALTER`, `TRUNCATE`, `OPTIMIZE` and other table procedures, `ANALYZE` | nothing: they bring no data from another table, and their success would pass for the load that a failed insert still owes |
| A read tagged with a Superset dashboard | a view of the dashboard's job (see "Dashboards") |
| Any other read | nothing |
| A write its client canceled | nothing: the table is as it was, so the run before it still tells the job's state, and an `ABORT` would mark the table and all below it at risk |
| A failure before Trino let the user in, or read the statement | nothing, and a log line |
| A write whose table or job has a name that intake refuses for its length or its characters | nothing, and a log line |
| A failed write with neither a task nor an output, such as one on a missing table | nothing, and a log line |

A refused impersonation carries the name, the groups and the client info
of the person claimed. Trino gives a query's type only once it has checked
its user, so a failed query without a type is never recorded. Nor is one
that ran as another user than its principal and names no table, whatever
its type: nothing in it proves that Trino let the user in.

A write's job is named `user/dag/task` when its client info names an
Airflow task, and `user/catalog.schema.table` after the table written
otherwise. The user is Trino's own, so copied client info stays under the
name of whoever copied it. Inside a part, `%`, `/`, control characters
and, in a table's, `.` are written as `%` and two hexadecimal digits, so
no two jobs share a name. A task whose name is too long for intake counts
as none, so the job is named after its table.

The team is that of `relay.users` for the user, else the one team their
groups name through `ownership.people`, sent in `Saravus-Team`. With no
team or several the header is left out, and the job is `unowned`.

Tables are named as Trino's OpenLineage listener names them, under
`relay.datasetNamespace`, so the same aliases cover both. Trino's own
tables are left out of the inputs: the `system` catalog, every
`information_schema`, and hidden tables such as `daily$files`. Trino
lists the table a `MERGE`, `UPDATE` or `DELETE` changes as an input; it is
kept as one only if the statement also reads it as a source.

An input whose name intake refuses is left out, and the query is recorded
without it: a log line gives the query and how many were left out.

Each query gives a START at its creation and a COMPLETE or FAIL at its
end, for one run with a random UUID. They carry the rows written, except
for a `DELETE`, and never the statement or its plan. Both events carry the
query's ID, in the standard `externalQuery` facet. A failure is
described by Trino's error code and type, since its message can quote the
query's values.

### Dashboards

With `relay.dashboards`, a `SELECT` with the client tag
`superset.dashboard=<id>` is recorded as a run of the dashboard's job, of
kind dashboard, in a job namespace apart from the writes'. All the charts
of a dashboard feed that one job. The tag is set by
`senders/superset/dashboard_tags.py` from an ID the browser sends, so it is
a label: the team comes from `relay.dashboards.list` alone, and otherwise
the job is `unowned`. The job is named by the ID, or `name (id)` when the
list gives a name.

The tag counts only from one of `relay.dashboards.principals`, who
authenticated, and only as a whole number from 1 to 2 147 483 647. One that
is malformed, from anyone else, or beside a different one is counted as
`mistagged` and not recorded. At most `relay.dashboards.maxOthers`
dashboards that are not listed are recorded from the relay's start, so
forged IDs make at most that many jobs each time it starts; the others are
counted as `crowded`. A failed query that names no table does not make an
unlisted dashboard one of them, and is not recorded until another query
has.

A dashboard load is one query for each chart, and pages refresh
themselves, so a successful view is sent only if it reads a table not sent
for that dashboard in the last five minutes, and is counted as `throttled`
otherwise. Every other failure is sent, and every success after it until one that
began later than the failed query, which is then the job's newest run. A
canceled read is left out, and so is one of Trino's own tables alone.

### Sending

One event is sent at a time, and each job's in the order its queries
ended. While a query is tried again after an error that can be its own,
the later ones of its job wait behind it and other jobs' go on. The
token is read from its file for every event, and without one nothing is
sent.

| Intake | The relay |
|---|---|
| cannot be reached, or there is no token | sends nothing, and tries again after 1 second, then twice as long each time, up to a minute |
| 429 or 503 | sends nothing until `Retry-After`, up to a minute, then tries again |
| 502 or 504, or a connection that ends without an answer | tries this query again after the same waits, and sends other jobs' meanwhile |
| another 5xx | the same, ten times in all, then drops the query |
| any other refusal, a redirect included | logs it and drops the query |
| `duplicate` for an event never sent before | the same, as a sign that another sender uses the run's ID |

At most `relay.queue` queries wait, and 64 MiB of events. A full queue
drops the queries being tried again first, then its oldest, never the
one being sent. The log gives the status of a refusal and intake's own
words for it, and quotes nothing else from an answer. When asked to
stop, the relay goes on sending for at most `relay.drain`. What is
dropped or waiting when it ends is lost.

`GET /status`, on the same address, gives how many queries wait and the
counts since the start, also logged every minute in which they changed:
`queued`, `sent`, `refused` by intake and `dropped`, and what was not
recorded: `created` events, `repeated` and `unreadable` ones, and the
queries that were `unrecorded` (no data moved), `unproven`, `unnamed`,
`unstorable` (a write's table or its job, or every table a dashboard
read, has a name intake refuses), `canceled` or left to `airflow`, or the
reads that were `throttled`, `mistagged` or `crowded`.
`unstorableInputs` counts the inputs left out of recorded queries.

## Configuration

`intake` reads one YAML file, given with `--config`, once at start
([ADR-0007](adr/0007-configuration.md)). Unknown keys are refused and
every error is listed at once. It holds the `senders` (issuer, audience,
kind, where to find the keys, and the workloads that act for many teams),
the `ownership` patterns, the
`datasets` aliases and kinds, and the
`intake` limits. The database URL is read only from
`SARAVUS_DATABASE_URL`, so the file can sit in a ConfigMap and the URL in
a Secret. `web` needs only the URL; given the same file, it reads the
`health` section (see "Health"), the kinds of the `datasets` section, the
`metrics` and `catalog` sections
(see "Live state"), the `links` (see "Links to other tools"), and the
`login` section with `ownership.people` (see
"Login and sessions"). `relay` needs only the `relay` section, and
`ownership.people` to read groups by.

Ownership patterns are regular expressions. A workload's namespace, a
person's group and a person's job namespace must match a pattern whole; a
dataset's `namespace/name` matches wherever the pattern finds it, so a
dataset pattern starts with `^`. The first pattern that matches names the
team, with `$1` and so on taken from it. An issuer and its keys must use
https, except on a loopback address: a `jwksURL`, the key set's address
from discovery and every redirect while fetching the keys. With a
`jwksTokenFile` no redirect is followed.

Engines name one table in different ways, so `datasets.aliases` gives
each of those names the same one, at intake
([ADR-0011](adr/0011-dataset-aliases.md)). An alias must match a
dataset's `namespace/name` whole, and the first that matches decides. A
changed alias applies to events received afterwards.

A dataset is drawn as a topic or as a table, which decides what it is
judged by (see "Health") and what is asked about it (see "Live state").
Each entry of `datasets.kinds` has a `match`, which must cover the whole
`namespace/name` after aliases, a `kind`, `topic` or `table`, and a
`label`, what the card calls it
([ADR-0033](adr/0033-dataset-kinds-from-the-configuration.md)). The first
that matches decides. A dataset no entry covers is a topic when its
namespace starts with `kafka://` and a table otherwise, and one without a
label is a `TOPIC` or a `TABLE`, with `KAFKA` or `ICEBERG` before it when
its namespace has that scheme. `web` applies the entries to each dataset it
reads from the store, so after a restart a changed entry holds for datasets
already recorded. The `topic` column holds what `intake` saw in the
namespace alone; `web` goes by it when no entry covers the dataset. An entry
holds for a dataset known by its name alone too, whose row was not read yet;
one that no entry covers is then a `DATASET`. The
label is up to 24 letters, digits, spaces and `. _ / ' -`, with a letter or
digit at both ends. The interface writes it in capitals on a card, which
cuts a long one short, and in small letters elsewhere.
[docs/saravus.example.yaml](saravus.example.yaml) documents every key,
and a test loads it. [compatibility.md](compatibility.md#message-brokers) says
what is known of a broker's topics and queues, and what is not read.

An `actsFor` entry needs a ServiceAccount's `namespace` and `name`, given
whole and not as patterns, and at least one of `jobNamespaces`. The
namespace may match no `ownership.workloads` pattern, so that the workload
gains no team if it is taken off the list. A person's issuer cannot have an
entry. What its `rate` leaves out is that of
`intake.rate`.

## Login and sessions

With a `login` section, `web` logs people in through an OpenID Connect
provider ([ADR-0014](adr/0014-login-and-sessions.md)). Without one it has
no login and every view is whole; `demo` never has one. `web` starts
while the provider is down: it reads the provider's discovery document at
the first login, and checks that it names the configured issuer and only
https endpoints.

| Route | Does |
|---|---|
| `GET /auth/login?return=` | sends the browser to the provider; `return` is the path to come back to |
| `GET /auth/callback` | redeems the code, makes the session and goes back to that path |
| `POST /auth/logout` | drops the person's sessions and answers `{"next":"..."}`, the page to go to |
| `GET /auth/logged-out` | says that the session has ended |
| `GET /api/v1/me` | the person's name and teams, and whether they are an admin; 404 without a login |

A login uses the authorization code flow with PKCE, `state` and `nonce`,
which travel with the return path in a cookie sealed under a key made at
start and valid for ten minutes. Each login has its own cookie, so
several tabs can log in at once; past 6 KiB of them the oldest are
cleared, since proxies limit the size of a header. `web` authenticates to the provider with
`assertionFile`, a token sent as a client assertion, or with
`clientSecretFile`; either is read on every request. The ID token is
checked as senders' tokens are, then its `azp` and its nonce. A callback
that fails shows a page with the reason and a link, and never redirects.

Without a session a page redirects to `/auth/login` and every route under
`/api/` answers 401. A page with a journey on screen keeps it and offers
to log in again; any other goes to log in at once. Both come back to the
same URL, which names the unfolded cards. A tab that logs out tells the
browser's other tabs over a `BroadcastChannel`, and each leaves, to be told
that it is logged out. A 401 in such a browser carries `"loggedOut": true`,
on which a page leaves too, its journey included. `/healthz`, `/readyz`,
`/source` and the interface's files stay open; they hold nothing recorded.

The session's cookie, `__Host-saravus`, holds 32 random bytes and is
HttpOnly, Secure and `SameSite=Lax`. When `publicURL` is http on a
loopback address it is `saravus`, without Secure. `internal/session`
keeps the sessions in memory, with the refresh token and the teams that
`ownership.people` gives the person's groups. A session in use, by a
request or an open stream, refreshes 30 seconds before its access token
expires; requests arriving together share one refresh.

| Event | Result |
|---|---|
| the refresh gives an ID token | the teams are those of its groups |
| the refresh gives none | the teams stay as they were until the next login |
| the provider refuses the refresh, or its ID token is not valid or names someone else | the session ends |
| the provider gives no usable answer (none, 5xx, 408, 429) | it is asked again every 10 seconds; the last teams hold until 15 minutes after the access token expired, then requests get 503 |
| the provider issued no refresh token | the session ends with its access token |
| `login.maxAge` after the login (12 hours by default) | the session ends |
| `web` restarts | every session is gone; browsers log in again, with no page shown while the provider's session lasts |

A stream asks for its viewer before each thing it sends, `alive` events
included, so it ends with its session: it sends `failed` with the status
a plain request would get.

A logout must come from the same origin. It ends every session of the
person in this process, in other browsers too: those log in again, with
no page shown while the provider's session lasts. The browser that logged
out keeps a cookie, `__Host-saravus-out`, until someone there follows the
link to log in again. Until then `/auth/login` and a login under way show
that they are logged out, so that no other open tab logs them in again.
The interface's page is sent `no-store` and reloads when the browser
restores it, so the Back button shows nobody else's view.

`next` is the provider's `end_session_endpoint` when it has one, whether
or not a session was found here, with `/auth/logged-out` to come back to.
No token is put in that URL, so a provider may ask the person to
confirm, as Keycloak does.

Beside a login, a `tokenFile` for metrics or the catalog is refused at
start, since everyone would see what that one token may read. Live state
is read with each person's own token instead (see "Live state").

### Audit

With a login, `web` writes one JSON line for each view of a journey or a
history. It goes to standard error with the other logs:

    {"time":"2026-12-22T09:14:03.251760572Z","level":"INFO","msg":"view","subject":"5f0c...","username":"alice","hop":"d-31b0...","page":"journey","result":"shown"}

| Field | Holds |
|---|---|
| `subject`, `username` | the person, as the provider names them |
| `hop` | the ID asked for, cut to 128 bytes; a real one is shorter |
| `page` | `journey` or `history` |
| `result` | `shown`, or `not found` |

Requests with the same session, hop and page are one view until more than
five minutes pass without one. An open stream keeps its view going, so
refreshes, reconnects and reloads write nothing. A result other than the
last one starts a new view: a hop lost while its stream is open, or shown
after being refused. `web` keeps at most 10,000 views in memory; past
that, each request that would start one writes a line.

A hop hidden from the person and one that does not exist are both `not
found`, as they are in the answer. A request that fails for another reason
shows nothing and is not a view, and neither is the list of journeys. The
line names the hop asked for, not the others drawn in its journey.

No line holds a token, a cookie or a session ID. The lines do name
people, and are kept for as long as the operator's log store keeps them.

## The store

`internal/store` defines one `Store` interface with two implementations:
Postgres 16 or later (`internal/store/postgres`, pgx over a connection
pool) and memory (`internal/store/memory`, for tests). One contract suite,
`internal/store/storetest`, runs against both
([ADR-0005](adr/0005-the-store.md)).

Postgres holds five tables of lineage: `datasets`, `jobs`, `edges` (a job
reads or writes a dataset), `runs` and `raw_events` (the events as they came,
with sender and team, keyed by the deduplication key and the day). The key of `runs` is the
run's ID, then its job's namespace and name; the parent's ID and job are
columns that need not name a recorded run.

`RecordAll` applies a group of events in one transaction
([ADR-0028](adr/0028-events-saved-in-groups.md)), and `Record` is a group of
one. The transaction reads which keys are recorded and who owns the jobs, and
decides each event in turn. `internal/store/merge`, which the memory store
keeps its rows with, folds the accepted events into one row for each dataset,
job, edge and run, and one statement writes each table. A repeat, even one sent
concurrently, changes nothing: its key is there already, or its insert finds
it, and then the group is decided again. So it is when another transaction
took one of the jobs. A group that Postgres refuses for a value is saved in
halves, until the event that holds it fails alone.

Raw events are in `raw_events`, in a part for each day, in UTC, on which
`intake` received them
([ADR-0035](adr/0035-raw-events-by-day.md)). A save looks for keys in all
parts. `intake` makes parts 7 days ahead, and an event whose day has none makes
it. With `retention.rawEventsDays: 0` none of this is written or
read, and a repeat is recorded like the first.

Rows are locked in one order, whatever order the events name them in: events
by key, datasets by name, jobs by name, edges by job and dataset, and runs by
key. Each statement sorts its rows, since the planner may join them in any
order. The notes of what changed come last (see "The list of
changes"). Groups that share rows wait for each other and do not deadlock.
`Prune` locks the rows it deletes in that order too. A transaction that
Postgres ends for a deadlock all the same, or that finds a job or a dataset
deleted since it read it, is done again. Listings order text
with `COLLATE "C"`, so the order does not depend on the database's locale.

`runs.engine_id` holds the ID the engine gave a run: a Flink job ID alone, or
the ID of a Spark application, an Airflow DAG run or a Trino query after the
engine's integration and a slash, as in `SPARK/app-20261016021402-0007`. A
Flink job ID holds no slash, and only those are compared with the Flink job
that last wrote a table.

`last_seen` of a job and a dataset is kept to the minute
([ADR-0027](adr/0027-dates-to-the-minute.md)). A job's or a dataset's row is
read without a lock, and written only when the event changes it, so events
that name one busy dataset do not wait for each other. Events of one minute
that disagree on a dataset's team or topic are settled by what they say, like
events of one time. The time a job's kind and integration come from is exact.

Retention: unless the configuration's `retention` section says otherwise, raw
events are kept 14 days, for debugging, runs 90 days, and jobs, datasets and
edges 400 days after an event last named them. `intake` logs the three dates
before it removes anything. Whatever its age, what a journey is drawn from stays
([ADR-0034](adr/0034-what-a-journey-needs-stays.md)): the 84 newest runs of
each job, a run that another one names as its parent, and a stream whose
newest run has no end, with its edges and datasets.

`Prune` drops the parts of raw events whose whole day is past the limit, and
waits a second at most for each. It deletes the rest in transactions of at
most 5,000 rows, or 200 jobs, and goes on until nothing is left to delete. A
deleted run may have been the last one below another, so it then looks at the
jobs of the parents again. Each transaction stays done whatever happens to the
next. Postgres ends a statement after 30 seconds, and the kind of data it was
for is then left until the next pass, while the others go on. An advisory lock
lets one process prune at a time; `Prune` returns `ErrPruning` to another.

### The recorder

`internal/recorder` stands between intake's handlers and the store. A handler
gives it an event and waits. Four workers each save what waits for them, up to
500 events, in one transaction, and the handlers answer after the commit. A
job's events always go to one worker, by a hash of its name, and those of a
dataset without a job by the dataset's. Nothing waits for a group to fill, so
groups grow only with what arrives while the one before is saved.

The events that wait or are being saved hold 64 MB at most. Past that, or when
an event is not saved within 5 seconds, intake answers 503 with `Retry-After`.
A transaction that others, such as pruning, get in the way of is begun up to
five times. Then each half of its events is saved on its own, and an event
that still fails alone gets the same 503. When Postgres's disk is full, the
whole group gets it at once.

`Close` saves what waits before `intake` ends. A sender that hangs up does not
stop its event from being saved.

### The list of changes

The transaction that records events also writes to `changes` which hops
they changed: the events' jobs and the datasets they name, each once. `Prune`
does the same for each hop it deletes something of
([ADR-0021](adr/0021-the-change-list.md)). `Changed` returns the hops noted
since a cursor, with the jobs of the runs up to 10 levels below a changed
run, found by its ID and its job, since those read their schedule and failure
reason from it. `Hops` returns the rows, edges and runs of some hops in one
read, with the teams at both ends of those edges, and `Teams` the teams of
some hops. `Read` makes several of these reads at one moment.

The cursor is the Postgres snapshot of the last read. The next read takes
the rows of the transactions that snapshot did not see, so the order in
which transactions commit does not matter. Reading a cursor changes
nothing in the database, and any number of readers can each keep their own.

`changes` is partitioned. Every 10 seconds `intake` looks whether to open a
new part, after 5 minutes or 500,000 rows, and drops the parts closed over
an hour ago or beyond 5 million rows. `change_parts` lists them. `Changed`
says that everything must be loaded instead when it cannot tell what
changed: rows the cursor had not seen were dropped, more than a million
rows came after it, the cursor is ahead of the database, or it comes from
another database, an earlier timeline or a table that was made again. After
a restore or a failover, that is what a reader gets. It says the same when
the changed runs and those below them, counted at each level, are over
200,000, so that what a sender records cannot make a read time out.

Rows changed by hand are not noted. The statement that hands the jobs of
one owner to another ([A job's team](#a-jobs-team)) is such a change: `web`
finds it when it reads the owners of all hops, within about a minute, and logs
an error for each hop. Other rows it finds when it compares its graph with the
store, within about an hour. Restarting `web` shows them at once.

### Migrations and errors

The migrator is saravus's own: numbered SQL files embedded in the
binary, applied forward only, each in its own transaction, all under one
session-level advisory lock, so replicas starting together migrate once. A
process that finds the lock taken asks for it again 4 times a second
([ADR-0026](adr/0026-upgrades-one-release-at-a-time.md)).

`schema_migrations` lists what was applied. Its column `needs` holds the
lowest migration a binary must know to run on a database with that one; a row
without it needs its own. A binary runs on a newer database when every
migration it does not know allows it, and is refused otherwise. CONTRIBUTING.md
says how a file states it.

An `intake` of the previous version may be recording events meanwhile, so
a migration locks at most one table that was there before it: holding
one and waiting for another could deadlock with an event. A test applies each
file to Postgres and refuses one that locks two. Should Postgres still end an
event's transaction to undo a deadlock, intake tries the event again.

What asks for a table after a migration does waits behind it. So a migration
that cannot have its table within a second is undone and tried again a little
later ([ADR-0039](adr/0039-a-migration-lets-go-of-a-table.md)).

Events wait while a plain `CREATE INDEX` reads their table, and get a 503 when
that takes over 5 seconds. A file marked to run outside a transaction builds
its index with `CREATE INDEX CONCURRENTLY`, and events are recorded meanwhile.
A build that fails leaves an invalid index, which the migrator drops before
it tries again. One that Postgres finished after its process had died is
kept.

Migration 10, `run_key`, changes the key of `runs`, which an `intake` from
before it cannot use. Stop every such `intake` before the first `intake` or
`web` that knows this migration starts. One left running answers 500, without
`Retry-After`, to every run event from then on, and those events are lost
unless their sender tries again later; it still stores events of a job or a
dataset alone. While the parents are filled in, just before, it stores most
events as usual, but one for a run already filled in waits for the rest, as
do later events of its job, and gets a 503 with `Retry-After` past 5 seconds.
A `web` from before the migration goes on reading, but has no index left to
find the runs below a changed one with. On a database with hundreds of
thousands of runs, its read of the list of changes can take seconds and then
time out, over and over. Replace every `web` right after the migration.

Errors that mean the database cannot be reached become one "unavailable"
error, which intake and the journey API answer with 503.

## The journey API

`web` and `demo` serve the same API and interface; only the source of
the journeys differs.

| Route | Answer |
|---|---|
| `GET /healthz` | `ok` as plain text |
| `GET /readyz` | `ok`; for `web`, 503 until the graph is first loaded |
| `GET /source` | a redirect to the source code: `sourceURL`, or the binary's own commit |
| `GET /api/v1/journeys` | the home view: dashboards and end tables, worst first |
| `GET /api/v1/journeys/{id}` | one journey as JSON |
| `GET /api/v1/journeys/{id}/live` | the same journey as Server-Sent Events |
| `GET /api/v1/hops/{id}/history` | one hop's full history, newest run first |

The rail's "Source code" link opens `/source`, so another `sourceURL` needs
no new build of the interface. A binary built from a tree with uncommitted
changes, or without git, names no commit and leads to the repository alone.

Any other path under `/api/` answers 404 as JSON. Every other path serves
the interface: a file from the build if one matches, else `index.html`,
so deep links load the page.

Both journey routes take `direction` (`upstream`, the default,
`downstream` or `both`) and `depth` (a whole number from 1 to 10, default
3). Anything else answers 400. A hop that does not exist answers 404. Both
also take `through=<side>:<team>`, repeatable, which opens another team's
box: `through=upstream:team-finance`. One that names no box of the journey
is ignored, so an old link still opens, and so are those past the first 100
different ones.

### The document

A journey holds its `root`, `direction`, `depth`, `observedAt`, `hops` and
`edges`. A hop has a role drawn as its silhouette (`dataset`, `job`,
`dashboard`, or `collapsed` for another team's part) and a kind drawn as
its icon. It also has a state (`ok`, `late`, `failed`, `unknown`), one
figure, its evidence (source, observation time, summary), and the detail
an unfolded card shows. A hop is `ok` only on evidence; without evidence
it is `unknown`, with the reason in its figure. An edge's flow is `idle`,
`flowing` or `missing`. A box carries none of these but its team and a `box`
object: its `side` of the root, `upstream` or `downstream`, and whether it
`continues`.

The detail of a card lists its live reads that have no answer in `noAnswer`:
`[{"from":"catalog","refused":true}]`. `from` is `checkpoints`, `alerts`,
`lag` or `catalog`. A refused read is listed even where the reason on the card
does not mention it, and `refused` is false for one that failed. A number whose
read has no answer has `"refused":true` or `"failed":true`. All are sent only
to a client that adds `marks=1` to the address, on either route
([ADR-0041](adr/0041-a-refused-read-ends-a-freeze.md)).

Times travel as absolute instants. The interface measures relative times
against the journey's `observedAt`, so a journey reads the same however
late it is drawn. `web` judges a journey at the time its graph was last
level with the store, and that is its `observedAt`.

### Server-Sent Events

`/live` sends a `journey` event on connect, which carries the whole
document, then an event per refresh, and one after a recorded event that
changes what the recorded events say in that journey. A client that adds
`changes=1` to the address is sent these as `change` events
([ADR-0038](adr/0038-an-open-journey-is-sent-as-changes.md)), and any other
as whole journeys. A recorded event that changes nothing the viewer sees
sends nothing, so the timing of a stream does not show when other teams
are active. Figures read live and the passing of
time are not compared: they reach the viewer at the next refresh, or with
the next change. A journey equal to the last one sent is not sent again.
People with the same teams who look at the same thing share the recorded part
of a journey, and it is drawn again only when a hop it consulted changed
([ADR-0030](adr/0030-open-journeys-share-their-drawings.md)).
When building a journey fails, the stream sends a
`failed` event with the message and the status a plain request would have
got, then closes; the client closes its `EventSource` and asks with a plain
request. A dropped stream is the `EventSource`'s to reconnect. When the
browser gives up because the connect was refused, the client falls back
to a plain request at once, then after 3 seconds, doubling up to 30
seconds, until a `journey` event resets the count.

A change looks like this, with each hop and edge that differs from what the
stream sent last, whole:

    {"after":0,"observedAt":"...","hops":[],"edges":[]}

`after` counts the changes sent since the last `journey` event. When a hop or
an edge joins, leaves or moves, a `journey` event comes in its place. The page
builds the whole journey from them. When a count is missing, or a change names
a hop it does not have, it closes the stream and asks with a plain request.

The stream also sends a named `alive` event every `--alive-every` (10
seconds by default), carrying the time and the interval in whole seconds:
`{"at":"...","everySeconds":10}` ([ADR-0008](adr/0008-a-quiet-stream-and-an-absent-store.md)).
The time is the server's, by the clock journeys are observed by, and the
answer with the list carries it in its `Date` header: the interface tells
old data by it, whatever the browser's clock says.
The client treats a stream that sends nothing for two and a half
intervals as stopped, and assumes 10 seconds before the first `alive`
event. A stream that stopped reads "reconnecting" and is replaced by a
plain request, as a refused one is.

### The contract

The types in `internal/journey` are the wire format. Golden files in
`internal/demo/testdata` pin the JSON of the journeys, summaries and
history, `internal/journey/testdata/changes.json` a journey with changes
to it and what they make of it, and `internal/journey/testdata/wire.json`
lists every enum and field. The interface's contract test (`web/src/api/contract.test.ts`)
reads the same files, and its decoder refuses any field it does not know.
A change to the document fails on one side of the wire until both agree.

### Source

The server reads journeys through the `Source` interface in
`internal/server`: `Journey`, `Follow`, `Summaries` and `History`.
`Follow` gives a stream a channel that says when there may be something to
send, and a function that then gives the journey, or says that nothing
changed in it for this viewer.
`internal/demo` implements it for `demo` and `internal/storesrc` for
`web`. The server validates what a source returns before answering, so an
invalid journey answers 500 and is logged. Each takes the viewer, `Follow`
each time a journey is asked of it. The server asks who that is at every
request, refresh and recorded event; without a viewer it asks as someone who
sees nothing. The viewer is the
session's (see "Login and sessions"); `web` without a login asks as
someone who sees every hop.

`storesrc` draws the recorded jobs, datasets and edges, with the state
the health rules give each hop. What was recorded about it is shown as
dated evidence from `openlineage`: for a job its latest run and how it
ended, with the recent runs in the unfolded card; for a dataset the job
that last read or wrote it. It draws from `internal/graph`, which holds
the recorded hops in memory and gives the hops, edges and boxes around the
root as the viewer sees them; `storesrc` then writes the texts of those
hops alone and asks the metrics and the catalog about them. It asks only
once the store has confirmed that a hop, and each stream whose lag is asked
for it, still has the team the graph gives it. A history is read from the
store, and the same transaction gives the owners that decide who may read
which run. A hop's identifier is `j-` for a job or `d-` for a
dataset, followed by 32 hexadecimal digits: the first 128 bits of the
SHA-256 of its namespace and name, so it stays the same across restarts,
fits in a URL, and two names cannot be found that share one.

### The graph in memory

`web` reads every hop of the store once, then keeps the graph level with it
from the list of changes
([ADR-0022](adr/0022-the-graph-in-memory.md)). One goroutine does both:

- Once a second it asks `Changed` for the hops noted, and puts each at the
  back of a queue unless it waits there. It reads the front of the queue
  with `Hops`, up to four reads at once of 250 jobs or 2500 hops each,
  applies the answers as one change, and tells the open journeys.
- A load names every hop with `Owners` and reads them through the same queue
  into a new graph, then reads once more those noted meanwhile. Viewers are
  drawn the old graph until the new one takes its place at once. A load
  happens at start, when `Changed` says that everything must be loaded, and
  when it fails three times in a row from the cursor but answers without
  one. When the list says so during a load, that load starts over, once.
  After that, or when the list fails during a load, the load goes on without
  the list and ends as of the last read of it, and another follows.
- A load begins at the earliest a minute after the last one ended, and three
  times as long after it as that one took. Loads are then under way a quarter
  of the time at most, whatever the list says. While one waits, the list is
  not followed, and the time the graph is level with stands still.
- Every minute `Owners` gives the team of every hop. A hop drawn for another
  team, or that is gone, is taken out of the graph drawn from until it is read
  again, also during a load and while the list cannot be read. When the owners
  cannot be read for five minutes, the hops set aside are taken out too.
- When `Hops` fails and the store answers the next `Changed`, the portion is
  read again in quarters. A read of those is given 20 milliseconds a hop, 250 at
  least and 5 seconds at most, so that hops which cannot be read are found
  soon. Such portions get at most two of the four reads while hops not read
  yet wait. A hop that failed on its own is read next once no portion is left
  to cut, for as long as the store allows. One that fails three times on its own
  is logged and set aside: it is shown as it was last read while its owner stays the
  same, and one of those set aside is tried again each minute.
- The first load does not wait for such hops
  ([ADR-0029](adr/0029-the-first-load-does-not-wait.md)). It starts from the
  name and the team of every hop. Once turns with a read that failed have
  taken 40 seconds in all, the hops not read yet are read without their runs,
  within 15 seconds, and the graph is drawn. A job is then `unknown` since its
  runs have not been read yet, and so is a table it writes, unless a job that
  reports rows makes it late. A table known by its name alone is `unknown`
  and puts nothing at risk, drawn or not, since some of its writers may not be
  known yet. An edge of a job not read yet shows nobody another hop for longer
  than `health.fadeAfter`, and stays between two hops the viewer sees anyway.
- An edge is held once both its ends are, with the teams they had when the
  edge was read. Until then it waits for the end that changed.

The graph is level with the store as of the time when the oldest change
still waiting could have been made, or the last read of the list when none
waits. That time never goes back. While the store cannot be read it stands
still, journeys and lists are drawn as of then, and the interface says so
once it is over five minutes old. Only access moves on: what a viewer sees
through an edge is hidden once the edge has faded by the clock. A history
answers 503 meanwhile, and so does every route until the first load is
over.

Every minute, whether or not changes wait, a sixtieth of the hops is read
again and compared with the graph. A hop that differs with no change noted
for it is logged as an error and read again, so a whole graph is compared in
about an hour. A hop that waits to be read is not compared. A part that
cannot be read is tried again a minute later, and passed over with an error
after three times.

### What a viewer sees

`internal/graph` applies the rule of
[ADR-0015](adr/0015-what-a-viewer-sees.md): it classes each hop it meets as
seen in full, as a neighbour's dataset, or not at all, and gives out no
hidden one but as a box. A dataset the viewer sees links to every job that
counts for them. The link of a hidden job says its team and leaves out its
name, its run IDs, its rows and its errors, so `storesrc` calls it "a job of" its
team, or "a job no team owns". The one way to that name is `Link.Ask`, for
asking the store and the metrics API. Risk passes through no hidden hop.

`internal/view` holds the same rule as plain functions, `Classify` and
`Hide`, and `journey.Graph.Walk` the walk. Drawn with those, every journey,
list and history of random graphs is compared byte for byte with what
`storesrc` serves.

A walk stops at hidden hops
([ADR-0020](adr/0020-a-journey-stops-at-another-teams-box.md)). Those of one
team next to the hops drawn on one side of the root are one box, which takes
one step of depth, carries no state, count or risk, and has idle edges. A
hop at the greatest depth counts such a team once among the neighbours left
out. A box is labelled `OTHER TEAM`, or `NO OWNER` when it hides datasets or
jobs whose team is `unowned`, which nobody but an admin sees in full.

A box `continues` when a hop the viewer sees, and the journey does not draw,
can be reached from it in its direction through that team's hidden hops
alone. The search stops after 20,000 hidden hops and then says that it does.
Opening the box with `through` draws up to 20 of those hops, the nearest
first and then by name, and the walk does not go on from them. An opened box
that still `continues` has more.

| Served | What is withheld |
|---|---|
| Inputs, outputs, evidence and status of the viewer's dataset | the names of other teams' jobs; several of one team are listed once |
| The history of the viewer's dataset | for another team's run: its ID, which is replaced by one that two jobs' runs never share, its failure reason, and its row count, which covers every table it wrote |
| A failed run of the viewer's job | a reason taken from a run above it that belongs to another team, or did when it was read |
| The cadence and the state of the viewer's job | a schedule taken from a run above it that belongs to another team, or did when it was read |
| The lag of another team's stream on the viewer's topic | the metrics API's error message, which can quote the job's name |
| Another team's dataset | everything but its name, kind, team and the viewer's own jobs on it, until the catalog answers |

A box's identifier is `b-` and 32 hexadecimal digits of an HMAC of the
root, the side and the team, under a key made at start, so it changes when
`web` restarts. Boxes and their edges come last in a journey, and a
neighbour's dataset is placed by when the viewer's own jobs first named
it, so the order of hops says nothing about hidden ones. A box says that
the path goes through a team, not that a given input feeds a given
output. It has no journey or history of its own, and a hidden hop answers
404 like a hop that does not exist. Since a read is the sender's claim, a
team that claims to read a table it can name learns whether other teams'
jobs touch it, and which teams.

## Health

`internal/health` judges hops from the recorded runs each time a journey
is drawn ([ADR-0012](adr/0012-health-judged-on-read.md)). It reads
nothing itself. A hop is `ok` only on evidence, and every other state
says why in words. The runs of a job are summed up as facts when they are
read from the store, and the graph holds the facts alone: its
newest run, the newest that ended, when the next should end, and the like.
From them come the instant after which the job is late and the one after
which each of its edges fades, and a state compares those with the time.

A job is judged by its outermost runs: a run below another run of the
same job is a part of it. The store climbs at most 10 runs above each one
for the nearest schedule and, for a failure, the nearest error message. Each
step up needs the parent's ID and its job, and looks the run up by them in
one index, whatever the planner expects: many runs of one ID or of one job
do not make it read more. A run's error is its `errorMessage` facet or, when
that is blank, the first lines of Spark's `spark.exception`. The arguments of a
`spark-submit`, `spark-sql` or Python subprocess command that it quotes are left
out when it is recorded, and again when it is shown. The event itself is kept in
`raw_events` as it was sent.
A read of some jobs takes their outermost runs in one query: the
newest runs of each job, twice as many as it needs, climbed from all at
once. A job with more parts than that is read again on its own. The
store's connections run without JIT, since the planner prices that
climb far above its real cost.

| Hop | `ok` | `late` | `failed` | `unknown` |
|---|---|---|---|---|
| Batch job | the last run completed and the next is not due | past due, or running far longer than usual | the last run to end failed or was aborted | fewer than 5 completed runs, or too irregular |
| Stream job | running, with its last checkpoint younger than `metrics.streams.lateAfter` | running, with an older one | its last run failed or was aborted and none has started since, or an alert naming it fires | running, with no checkpoint age read |
| Dashboard | viewed in the last 24 hours | never | the last chart query failed | not viewed in the last 24 hours |
| Table | written on time, by a job's runs or the catalog's snapshots | a job writing it, or the next write of a stream or of no known writer, is past due | never | no cadence to expect the next write by, or no write in the catalog |
| Topic | every stream reading it reports its lag | never | never | no stream reads it, or a lag was not read |

A cadence is learned from the last 14 completed runs. With a schedule,
which Airflow sends, the expected end is the scheduled start plus the
median delay; without one it is the last end plus the median interval,
once the runs have come at such an interval for longer than
`health.minTolerance`: a few by hand in a row expect no other.
Past it by more than three median absolute deviations, and at least 10
minutes, is late. Intervals of whole days are counted in
`health.timeZone`, so a nightly job keeps its hour when the clocks
change; the binary embeds the time zone data, so any zone works in an
image that has none. One missed night does not break a cadence; a
weekday schedule's weekends do, and the job is then `unknown`.

A run may take its schedule from a run above it that belongs to a job of
another team. For a viewer who may not read that job's name, the job is
judged by its own runs, as one without a schedule. How long an edge is drawn
follows from the job's own runs for every viewer.

A table the catalog knows is judged by its last write: the write's time
and rows replace those of the runs, and its writer is the job whose run
carries the write's Flink job ID. A table written by a stream, or by no
known job, is due again by the cadence of its write times, learned as for
a job without a schedule; a stream's need not have lasted that long. A snapshot that only rewrote files, which
Iceberg calls `replace`, neither counts as a write nor teaches the
cadence ([ADR-0017](adr/0017-maintenance-snapshots.md)), so a table whose
writer stopped turns late while compaction goes on. A table whose kept
snapshots are all rewrites is `unknown`. When the catalog cannot be read,
the runs judge the table alone.

A failed job's write edges are `missing`, and a run that completed within
the last `--refresh` makes its edges `flowing`. Every hop downstream of a
late or failed one is at risk from the nearest origin. An edge unseen for
twice its job's interval, and at least `health.fadeAfter`, is no longer
drawn; a running stream's edges stay, and a dashboard's fade only once it
has been viewed for that long without them.

## Links to other tools

`config.CompileLinks` checks the `links` section and compiles it
([ADR-0031](adr/0031-links-to-other-tools.md)), and `storesrc` gives each hop
of a journey that its viewer sees in full the links that cover it. They come
from the graph alone, so they stay while the store is away. The home view and
a history have none. [links.md](links.md) says how to write an entry.

An address must use `https`, or `http` on loopback, and write out its scheme,
host and port, with no user. One that does not is refused at start, as is a
placeholder that does not exist. An engine's ID fills a link only for a job
of that engine's integration. A value is percent-encoded byte by byte, so
that it stays the piece of the address it was put in. The interface, in `web/src/links.ts`, drops a
link whose scheme it does not accept, and opens the others in a new tab
without telling the tool where the reader came from.

## The Helm chart

`charts/saravus` installs `intake` and `web` in Kubernetes 1.30 or later
([ADR-0032](adr/0032-a-helm-chart-that-opens-nothing.md)).

| | `intake` | `web` |
|---|---|---|
| Replicas | `intake.replicas`, 2 by default | 1, not a value |
| Port of the pod | 8081 | 8080 |
| Service | `<release>-intake`, port 80 | `<release>-web`, port 80 |
| Tokens mounted | one for the API server, where the example configuration reads it | those of `web.tokens`, in `/var/run/secrets/saravus` |
| Disruption budget | at most one pod missing | none |

`<release>` is the release's name, followed by `-saravus` when it does not
hold that word. With `metrics.enabled` each pod serves metrics on port 9091,
which no Service leads to.

`config` holds the configuration file as text, and it reaches the ConfigMap
unchanged. `templates/_checks.tpl` parses it to refuse common mistakes, such
as a password in a URL; it cannot find every secret. The same file refuses
names that are not names, so no value can add YAML of its own, and it repeats
no value in what it says. `values.schema.json` refuses values the chart does
not know, and blank ones: Helm drops those with their defaults.

A pod that is asked to stop goes on serving for 5 seconds, while its Service
takes it out, then finishes its requests. `trustedCA` adds authorities to the
image's own through `SSL_CERT_DIR`.

`files/saravus.rules.yaml` is a link to `alerts/saravus.rules.yaml`. The
PrometheusRule leaves out the alerts of `prometheusRule.without`, by default
the one that fires when no relay is scraped.

`make chart-check` lints the chart, runs the Go tests in `hack/chart`, which
render it and read the objects, and checks these against the schemas of
Kubernetes 1.30 and 1.37, the Gateway API and the Prometheus operator. `make
chart-e2e` installs it in a kind cluster of its own, in a namespace that
enforces the restricted profile, beside a Postgres with a certificate of a
private authority. It sends events with a ServiceAccount's token and asks for
their journey. It starts from the published image of the minor version before,
upgrades while two senders each send one event after the other, and compares what they sent with what is recorded. It checks that
the network policies refuse the namespaces that are not listed, and that the
same requests pass once the policies are off. Last, it stops Postgres.

## Metrics

With `--metrics-addr`, `intake`, `web` and `relay` each serve Prometheus
metrics of themselves at `/metrics` on that address, and nothing else there
([ADR-0025](adr/0025-metrics-that-name-nobody.md)). It is off by default and
never on `--addr`. The page is there before the role is ready, and
`saravus_started` says when it is, for `web` once its first load of the graph
is over. Nothing asks who reads the page: the network has to keep others away.
[docs/metrics.md](metrics.md) lists the measures and the alerts.

`internal/metrics` holds them. It wraps the store and the source of
journeys, so neither measures itself. `internal/intake` gives each answer a
reason from a fixed list, and the relay's counts are read when Prometheus
asks. Every label's values are fixed in the code. A role pings Postgres
every 10 seconds, and a scrape reads the last answer, so it does not wait for
the database. The goroutine that keeps the graph leaves its figures in an
atomic pointer after each round of reads, `Source.Kept`, and a scrape reads the last
ones. Without the flag nothing is wrapped and Postgres is not
pinged.

`alerts/saravus.rules.yaml` holds the alert rules.

## The interface

### The stack

React and TypeScript, built by Vite. React Flow draws the canvas, with
saravus's own node and edge components; ELK computes the layout in a web
worker. Tailwind CSS handles layout over CSS custom properties, and the
graph's own styles are plain CSS. The icons are lucide's. The fonts are
the latin subsets of Atkinson Hyperlegible Next and Mono, embedded, so
nothing is fetched from another origin. A small router over the History
API serves three pages: home, a journey and a hop's full history.

### Tokens and the two switches

`web/src/styles/tokens.css` holds the colours, fonts, durations and
easings as custom properties. Colour means state, and the one accent means
flow. Two attributes on `<html>` switch everything else:

- `data-theme` is `dark` or `light`. Dark is the default; a person's
  choice is kept in `localStorage`.
- `data-motion` is `on` or `paused`. `prefers-reduced-motion` sets the
  default and the motion button flips it. It pauses movement only: data
  keeps updating while movement is paused.

### The card

A card is 148 by 64 pixels and unfolds in place to 420 by 448. Its
silhouette is an SVG path chosen by role, so outlines follow the shape: a
rounded rectangle for a dataset, a chevron for a job, a page with a folded
corner for a dashboard, and a hatched box naming the team for another
team's part. A job's notch and point flatten as it unfolds, since on a tall
side they would read as a dent and a bump, so an edge enters an unfolded job
on its straight side. A long name is shortened in the middle, since an
identifier's ends tell similar names apart, and the full name stays in its
title. When two names of a journey would come out the same, the start they
share is left out.

A box shows its label, its team and "owns this part", or "no team owns this
part" for `unowned`. It has no state and does not unfold. When it continues,
a `+` button opens it, and `-` closes it. The button lies below the box,
toward the side it opens on, clear of the edges. An opened box that has more says "more not shown". One that shows nothing says "nothing to
show", and a banner says whether nothing was found or the search stopped
before it found anything. Opening draws the journey again, and the focus
stays on the button.

A hop that an opened box shows has a link to its own journey, where the path
goes on: "journey", below the card, toward the side away from the box, and
beside "Full history" once the card is unfolded. The interface knows such a
hop by its edge to the box, on the side of the box away from the root. A
screen reader hears the link as "journey of" and the hop's name.

For a screen reader, a card is named by its kind, name and state, with "at
risk" and "unfolded" when they hold, and described by what Enter does. A box
is named by its team, and its description says that it does not unfold and,
when it continues, that the path goes on through it. An edge is named by its
two ends, as in "gold.revenue feeds team-finance's part". Tab follows the
path, each hop after those that feed it, with the journey's order where the
path does not say; the layout keeps the journey's order throughout.

State never rests on colour alone:

- each state has its own glyph (a filled dot, a triangle with `!`, a
  diamond, a hollow ring) beside its word;
- `late` and `failed` also carry a tint and a heavier outline, 1.5 and 2.5
  pixels;
- below 60% canvas zoom, a state other than `ok` also shows its glyph as a
  badge, a constant 14 pixels on screen;
- a hop downstream of a late or failed one has a dashed ring and an "at
  risk" tab that moves the view to the cause. With the cause outside the
  walk, the tab takes an upstream walk one depth further, or else opens the
  hop's own upstream journey at the greatest depth, as it does for a hop
  shown by an opened box;
- a `+n` chip counts the neighbours a greater depth would show and expands
  the depth by one. A neighbour the walk could never reach, such as a table
  fed by the same job as one on an upstream walk, is not counted. At the
  greatest depth, 10, the chip still counts but does nothing.

An unfolded card shows the team, the status and reason, the recent runs,
the cadence, the key numbers, each piece of evidence with its source and
age, what the hop reads and writes, links out, and a way to its full
history.

### Groups of hops

Hops that are alike share one card when they are 13 or more
([ADR-0036](adr/0036-the-browser-groups-hops.md)): those with the same role
and the same neighbours toward the root, where a neighbour in a group counts
as that group, and then the others of one role at the same distance from the
root. `web/src/graph/groups.ts` finds them in the journey the browser was
sent. The root, a box, a hop that an opened box shows and a hop on both sides
of the root are never in one. While the page is open, cards become a group
only past 20 and a group becomes cards only below 9, so an update does not
switch the drawing back and forth.

A closed group is a card of 212 by 104 pixels in the shape of its role, with
two outlines behind it. It says how many hops it holds, of which kind and team
or of how many, how many are in each state, and the name of the worst. It has
the outline, the tint and the badge of the worst state, and it ripples each
time a hop in it turns failed or late. The numbers count what the journey
holds. A box is never counted, and of the hops beyond, the card says only that
there are more. The dashed ring and the "at risk" tab show when every hop in
the group is at risk; when some are, the card says how many.

A press on the card, Enter, or its `+` button opens it in place, as a frame
with the hops as cards, 20 at a time. The frame's size depends on the number
of its hops alone. The worst come first, then those at risk, then the
journey's order. That order is made when the group opens, when a page is
turned and at each search; an update changes a card where it is, and puts a
new hop last. The search takes a part of a name, whatever its case, and each
count is a button that shows only its hops. Neither changes the size of the
frame. A press on a hop unfolds it in a card of its own beside the group, with
its own edges, and the view pans to it. Its place in the group stays,
outlined. An at-risk tab whose cause is in a group unfolds the cause the same
way.

Opening a group moves the focus to its first hop, and closing it moves the
focus back to the `+` button. For a screen reader, a closed group is named by
its counts, as in "group of 260 jobs: 1 failed, 3 late, 256 ok".

### Edges and motion

An idle edge is a grey line. A flowing edge is the accent colour with
droplets 26 pixels apart moving at 36 pixels a second. A missing write is
dashed in the failed colour with a ✕ at its middle.

An edge is a curve, unless the curve would pass behind a card that is not one
of its two. It then follows the way round that the layout computes, in level
and upright runs with rounded corners, from the middle of a side to the middle
of a side. `web/src/graph/routes.ts` chooses, from the places of the cards
alone, so a state that changes redraws no line in the other form. A card that
unfolds can. While cards move, the ends of a route move with them.

One line stands for all the edges between a group and another card. It flows
when any of them does. Its ✕ has the number of missing writes beside it, and
it is dashed only when all of them are missing.

A card unfolds in 220 milliseconds and folds in 180. A hop whose state
changes ripples for 600 milliseconds, and the live dot beats once per
refresh. With motion paused, the droplets stop, layout changes apply at
once and the ripples do not show.

### Freezing a journey

The freeze button holds the journey as last observed: its cards, edges and
times stay as they are, with a banner that gives the observation time. The
stream goes on behind it. Resuming draws the latest state at once, and says
that the view is current when the stream is live. A lost connection, a store
out of reach and an ended session are still said meanwhile, and none of them
ends the freeze. Cards fold and unfold as usual, and droplets follow the
motion button. Groups open, close, turn their pages and are searched.

The banner says whether a change has arrived since the freeze. A change is
any difference in the hops or the edges: a state, a value, a flow or a new
hop, but not the observation time alone. Once a change has arrived the banner
goes on saying that newer data is available, so a screen reader hears it once.

A frozen view keeps nothing that the latest journey no longer has. Each
journey from the stream is compared with the one on screen before anything is
grouped or drawn, so a hop that leaves a closed group counts too, and the
freeze ends when it lacks:

- a hop, a box or an edge
- a hop's name or team, or a name among its inputs and outputs
- the figure, the evidence, the detail, the runs, the cadence, the numbers or
  the links of a card, when none are left, but for a figure that is gone
  because its live read failed
- the failure reason, unless the hop's state changed too
- hops counted beyond a card, or the way on through a box

It ends too when the server answers that the journey is gone or refuses it,
and when a live read is refused whose answer the view may show
([ADR-0041](adr/0041-a-refused-read-ends-a-freeze.md)). The page then shows
the live state and says that the freeze ended because reading a value is now
refused, or because a hop, or another part, is no longer in the journey. It
cannot tell a hop that left the journey from one the person may no longer
see. A value that is replaced by another counts as a change and does not end
the freeze.

Another root, direction or depth, or opening or closing a box, ends the
freeze as well. So does following a hop's link to its own journey, and Back
then returns to a live view.

### The layout and the anchoring rule

ELK's layered algorithm lays the journey out left to right, with model
order keeping hops in the journey's order within a layer, so a layout run
again on the same journey puts every hop back where it was. It runs only
when the cards or edges change or a card changes size, never for a state
change or a hop that joins a closed group, so a live update leaves every card
in place.

When the layout does change, one card stays where it is: the card just
toggled, else the cause an at-risk tab last led to, until a card is
toggled, else the first open card on screen, else the first open group, else
the root. For a hop of a group, the group holds still instead. Its left
middle point holds still and everything else moves around it, so an update
that adds a hop leaves the first open card where it is. A card that an
update removes holds nothing, and the next in that order does. Cards tween
to their new places.

Unfolding can push the root off the canvas. If the root was in view when
the card was opened, the view pans once, after the tween, by the least
that brings the root back, never pushing the opened card out.

### The URL as the journey's state

A journey's whole view is in its URL:

    /journey/<id>?direction=upstream&depth=3&through=upstream:<team>&open=<hop>,<hop>&group=<name>

`direction`, `depth` and each `through` choose the journey, `open` lists the
unfolded cards, and each `group` names an open group. A group's name is a
short hash of its side, its role and what its hops have in common, so it holds
as hops come and go. One that names no group is ignored. The page shown and
the search are not in the URL. A change to a parameter replaces the current
history entry. An at-risk tab that opens the hop's own journey adds one, and so does
the link of a hop that an opened box shows, so Back returns to the box as it
was opened. That link keeps the journey's direction and depth, with no
`through`, `open` or `group`, and can be opened in a new tab. A full-history
page keeps the journey's URL in `from` and returns to it, open cards included.
The zoom and pan are not in the URL; the page keeps them while it stays open
and restores them once on that return, by the link or the browser's Back. Esc
folds every open card and closes every group. The rail's "current journey"
button returns to the last journey viewed in the tab.

### Degraded states

- **Loading:** "Loading the journey…".
- **No such hop:** the page says so and links back to the journeys.
- **No lineage yet:** the single hop is drawn, with a banner saying no
  lineage has been reported.
- **Connection lost:** the journey stays on screen with a banner over the
  canvas, moving no card, giving its observation time, and the live indicator
  reads "reconnecting" until the next event. A stream that falls silent
  reads the same.
- **Store or identity provider unreachable:** when a journey is answered with
  503, for the store only until `web` has loaded the graph, the journey
  stays on screen with a banner saying which cannot be reached and when the
  journey was observed, and the page asks again on the same schedule as a
  refused stream. The live indicator reads "unavailable" meanwhile. A page
  with no journey yet says the same.
- **Old data:** once the graph is over five minutes behind, because the store
  is away or many changes wait, a banner on the journey and on the home page
  says since when something may be missing. A frozen journey has it too.
- **Session ended:** the journey stays on screen with a banner saying so
  and when it was observed, and a link to log in again. The page asks
  nothing more for that journey, and the live indicator reads "session
  ended".
- **In no team:** the home page says that none of the person's groups names
  a team.
- **Failed:** the page gives the message. A layout that fails, or a layout
  worker that does not load, says so in a banner over the canvas.
- **Missing evidence:** the hop is grey and `unknown`, with the reason in
  its figure. A known failure stays as a dated observation.

## Tests

- **Go.** `internal/journey` tests the walk and validation, and pins the
  wire description. `internal/demo` pins the scenarios' JSON in golden
  files. `internal/server` tests the routes, the stream, its `alive` and
  failure events, the headers, and serving the interface. `internal/cli`
  tests the commands. `go test -race` runs them all.
- **Intake and the store.** `internal/lineage` pins the envelope to the
  schema and fails if the binary links the OpenLineage client's event or
  transport packages. `internal/sender/sendertest` runs an OIDC issuer in
  process, with discovery, keys and tokens signed with them, so token
  verification is tested without a network. The contract suite in
  `internal/store/storetest` runs against the memory store in every test
  run and against Postgres under the `postgres` build tag. It records its
  events one at a time, in one group, and in groups cut at random with repeats,
  and compares random histories with the memory store.
- **Recorded events.** `internal/fixtures/recorded` holds what unmodified
  engines sent, recorded by `make characterize`
  ([ADR-0009](adr/0009-recorded-fixtures.md)) and described in
  [docs/characterization.md](characterization.md). Intake's tests send
  every recorded event, in order and in reverse, and check the jobs,
  edges, owners and outcomes it leaves; `internal/replay` pins the
  journey drawn from them, from Kafka to a dashboard, in a golden file.
  `internal/fixtures/synthetic` holds what no engine was recorded
  sending, written by hand from the 2-0-2 specification: a dashboard's
  event, which names that directory as its producer, and events the
  schema refuses.
- **Health.** `internal/health` is tested on written histories: daily,
  weekly, hourly, weekdays only, a missed night, retries, and a night
  when the clocks change. One test goes through every kind of job, number
  of runs and outcome, and checks that a hop is `ok` only on evidence.
  Another compares random jobs with a plain judgement written on their
  runs, at the instants where a state changes and a nanosecond around them.
  `internal/storesrc` plays an incident from the failure to the recovery.
  `internal/graph` is changed hop by hop at random, and must draw as one
  made at once from the same records.
- **The graph kept level.** `internal/storesrc` records random events and
  prunes, in memory and in Postgres, and expects the graph kept level to be
  the one a new load gives: the same runs, schedules taken from other teams'
  jobs, and edges that fade. Other tests make the store fail at each read,
  and draw as many viewers during changes, prunes and loads: no answer mixes
  two graphs or is older than one before it.
- **Visibility.** One test of `internal/storesrc` searches every answer for
  the names, run IDs and reasons each of several viewers must not be served,
  and another varies the hidden hops of random graphs and expects the same
  answers.
- **Links.** `internal/config` fills every placeholder with hostile names, in
  a path, a query and a fragment, and reads each back from the parsed
  address; it also tries each kind of address that must be refused.
  `internal/storesrc` compares all the links two viewers get with those they
  should.
- **Kinds of datasets.** `internal/storesrc` draws one recorded store under
  several `datasets.kinds`, and checks what each card says and which
  questions reach the metrics API and the catalog. `internal/cli` starts
  `web` with one file after another on one database.
- **Recorded answers.** `internal/fixtures/answers` holds what
  VictoriaMetrics, vmalert and Polaris answered while a Flink job ran,
  recorded by `make characterize-answers`. A test ties it to its pins.
- **Trino's own events.** `internal/fixtures/listener` holds what Trino
  sent through its HTTP event listener for its own client, an Airflow
  task and Superset, recorded by `make characterize-trino`; its README
  lists the cases and how to read the events. Tests tie it to its pins
  and check each case.
- **The relay.** `internal/relay` posts those recordings to the relay, in
  front of an intake that answers, refuses, waits or hangs up, and checks
  every event it is sent. One test puts the real intake and each store
  behind it, and draws a failed insert's table before and after the next
  one succeeds. `make characterize-relay`, which is not part of
  `make check`, runs the relay beside a real Trino, with intake and
  Postgres, and checks the rows that writes, failures, refused users and
  tagged reads leave, and that a query does not wait while intake is down.
- **The identity provider.** `internal/fixtures/identity` holds what
  Keycloak answered to token exchanges, recorded by
  `make characterize-identity`; its README lists the cases. Tests tie it
  to its pins and check the claims and the refusals.
  `internal/oidc/oidctest` runs a provider in process that answers with
  them, with tokens signed there. The tests of `internal/session` log in
  through it with a clock they move, and fail if a token, a code or a
  cookie's value appears in the log.
- **Postgres.** `make test-postgres` starts Postgres in a container pinned
  by digest, runs the tests tagged `postgres` and removes it; Docker is
  needed. Beside the contract suite, these test the migrator (twice, under
  the lock, concurrently, a newer or renamed migration, a failed one
  leaving nothing, an index built while events are recorded and another
  process waits, a database from before `needs`), `intake` and `web` as commands against a real
  database, `intake` through an outage at its start and a later one, and
  replaying the recorded events twice through intake,
  which must change nothing the second time. The list of changes is tested
  with a transaction that commits after later ones, with parts closed and
  dropped while events are written and read, and with cursors from a copy
  of the database and from ahead of it. Groups that write the same rows in
  random orders must leave no deadlock in the database's own count, one table
  at a time. A test under the `crash` tag, run alone, kills Postgres while
  events arrive and looks for every acknowledged one. `make check` includes
  them.
- **Metrics.** `internal/metrics` pins every series and label value a role
  can have, and checks that the alert rules and docs/metrics.md name only
  and all of those. Against Postgres, one test records, refuses and relays
  events and draws journeys under names used nowhere else, and looks for
  them in each role's page. `make alerts-check` runs the alert rules' own
  tests with `promtool` in a pinned container, and `make check` includes it.
- **Interface.** Vitest and Testing Library, in jsdom, test the decoder
  against the Go side's golden files, the tokens' values, the silhouettes'
  geometry, the cards and their cues, the layout and anchoring, the way of
  each edge of three journeys with each card unfolded in turn, which hops
  form a group, the live hook's fallbacks and backoff, and the shell.
- **End to end.** Playwright runs the built binary as a real demo: one held
  at the failed step, one at the step before it and one moving on the
  timeline. It covers unfolding and folding by mouse and keyboard, the chips
  and the at-risk tab, the link of a hop past a box, followed in the page
  and in a new tab, the keyboard's reach and its focus mark, selecting text
  in a card, the return from full history, the degraded states, a stopped
  and a refused server, a layout worker that does not load, the large
  journey, an update that adds and removes hops around unfolded, selected
  and focused cards, edges that go round the cards between their two in the
  journey of 50 hops, a table with 300 readers whose groups open, close,
  turn pages, are searched, gain and lose hops, and stay open over a reload
  and Back, ripples and the live dot, the motion button with data still
  updating, a stream that falls silent and recovers, a store that cannot be
  reached, an ended session with the way back to its journey, and a logout
  that clears the other tabs. Screenshots of the incident, folded and
  unfolded, and of those groups, closed and open, in both themes with
  reduced motion, must match the approved images exactly, with only the live
  indicator masked.

Screenshots depend on the browser and its fonts, so they run in a pinned
image, `mcr.microsoft.com/playwright:v1.64.1-noble`, with Chromium set to
redraw whole tiles: a tile redrawn in part rounds its edges differently
from one page load to the next. `make e2e-web` builds on the host and runs
the suite in that image. `make check` does not run this suite.

### CI

Five workflows are in `.github/workflows`: `ci.yml`, `codeql.yml`,
`docs.yml`, `release.yml` and `scorecard.yml`, with Dependabot configured
beside them.
`ci.yml` and `docs.yml` together run the same gates as `make check`, split
into jobs; `ci.yml` adds a vulnerability scan and the Playwright suite in
the pinned image, where that job also builds the binary. Its `postgres`
job runs the script of `make test-postgres` against a service container of
the same image, by digest. Its `chart` job runs
`make chart-check` and `make chart-e2e`.

`release.yml` publishes a version from its tag
([ADR-0024](adr/0024-the-image-and-releases.md)). `hack/release/gate` first
stops for a commit that is not on `main` or did not pass every check. It runs
from the tagged commit, so it catches mistakes, and a ruleset for `v*` tags has
to keep others from publishing. `hack/release/build.sh` then builds
and checks every file, in a job that can only read the repository. The job
that publishes builds nothing: `hack/release/push.sh` pushes the image and
the chart that the build left, only if the registry says that the version is
not there. What gets signed and attested is the digest of the image that was
built, and that of the chart that helm pushed, once the registry gives the
same. On a pull request that touches any of this, the workflow runs the
build alone and publishes nothing.

## Live state

When `web`'s configuration has a `metrics` or a `catalog` section,
drawing a journey also asks about the hops on it
([ADR-0013](adr/0013-live-state-read-on-view.md)): a stream job for its
checkpoint age, its firing alerts and the numbers its card lists, a
topic for the lag of each stream reading it, and a table for its
snapshots. A batch job reading a topic reports no consumer lag, so only
streams are asked about a topic. Summaries and history ask nothing.

`internal/prom` asks a Prometheus-compatible API for instant vectors,
and `internal/iceberg` asks an Iceberg REST catalog for a table with
`snapshots=all`, which gives every snapshot's operation and the time of
each in one answer. Without a login, each client sends a bearer token
read from its `tokenFile` on every request, or none. Each waits at most
its `timeout` (5 seconds by default) and refuses an answer over 1 MiB,
16 MiB for the catalog. Queries are
templates: `{{job.name}}` is the job's name in lineage,
`{{job.metricName}}` the same with every character outside
`[A-Za-z0-9_]` written as `_`, as Flink's Prometheus reporter writes it,
and `{{team}}` the job's team. A dataset finds its table through
`catalog.tables`, the first pattern covering its whole `namespace/name`
after aliases; a dataset no pattern covers is not asked about, and
neither is a topic, whatever covers it.

Beside a login ([ADR-0016](adr/0016-live-state-read-as-the-viewer.md)),
`web` exchanges the access token of the person viewing for one naming
the section's `audience`, through its `scope`, and sends that. The
session keeps one token per audience and scope until 30 seconds before
it expires, and a refresh of the session exchanges again, so that a change
of group reaches the APIs when it reaches the filter. A refused exchange
is tried again after 10 seconds. An API whose section names no audience
is not asked, and its hops are `unknown` with "no audience is
configured". What a person sees of metrics is then what the API lets
their token read: with an API that applies no rule per person, a query
that names no `{{team}}` matches every team's job of that name.

The questions about one journey are asked at once, under one deadline,
the longer of the two timeouts. `internal/live` keeps each answer, or
failure, for `--refresh` and gives it to every view that asks the same
question meanwhile; beside a login, only to the views of the same
person, told apart by issuer and subject. A question in flight is waited for, not asked again,
and a viewer who leaves does not cancel it for the others. An answer
that fails, comes too late or holds no series leaves the hop `unknown`
with the reason. No answer turns a hop that the runs found failed or late
into `ok`, and risk is marked again once the answers are in.

## Measured sizes

From one build on 2026-12-18, with Go 1.27.4 and Node 26.12.1 on Linux
x86_64, the binary built by:

    CGO_ENABLED=0 go build -trimpath -ldflags '-s -w -X ...'

| What | Bytes |
|---|---:|
| `bin/saravus` | 16 134 304 |
| The built interface, `web/dist/app` | 2 202 804 |
| Of which `assets/` | 2 167 323 |
| ELK worker script | 1 631 868 |
| Application JavaScript | 450 378 |
| Stylesheet | 33 329 |
| Atkinson Hyperlegible Next, latin, woff2 | 33 996 |
| Atkinson Hyperlegible Mono, latin, woff2 | 17 752 |
| Both JavaScript files, each `gzip -9` | 614 011 |

The server does not compress its answers, so a browser fetching directly
from the binary receives the uncompressed sizes. The gzip figure shows what
a proxy that compresses these static files would send. It must leave the
answers under `/api/` as they are
([ADR-0037](adr/0037-journeys-are-not-compressed.md)).

Most of the binary's size beyond the demo's comes from the Postgres
driver, pgx, and the `golang.org/x/text` it draws in; the JSON schema
validator, the YAML parser and the JOSE library that verifies tokens
follow.

Layout time, measured on 2026-12-06 with an interface within 40 bytes of
this size, for the large demo journey at depth 10 (26 hops, 29 edges) in headless
Chromium 156, timed from the message to the ELK worker to its answer on
one machine:

| Layout | Three runs, milliseconds |
|---|---:|
| First after loading the page, in a new worker | 128, 131, 137 |
| After unfolding one card, in the same worker | 28, 28, 29 |

The same times for the stock journey at its release step, 50 hops and 52
edges, against a target of under 200 milliseconds in the worker. Measured
on 2026-12-24 on Linux x86_64 with the build command above, Go 1.27.4 and
Node 26.12.1, in headless Chromium 156 in the end-to-end suite's image, 40
samples a row:

| Layout | Median, milliseconds | Worst, milliseconds |
|---|---:|---:|
| 50 hops, first after loading the page, in a new worker | 179 | 204 |
| Of which starting the worker | 69 | 78 |
| Of which the layout, once the worker has started | 111 | 132 |
| 50 hops, after unfolding one card, in the same worker | 38 | 71 |
| 50 hops, after folding it | 38 | 78 |
| 26 hops, first after loading the page, in a new worker | 178 | 246 |

Every layout is within the target; with the worker's start added, the first
one after loading the page can pass it. Each row's median and worst are its
own, so the parts do not add up to the whole. The machine was shared with
other work, lightly loaded for this run. In four runs under a heavier load
the first layout for 50 hops, the worker's start included, had medians of
394 to 458 milliseconds.

These times come from a single machine, so they give a sense of scale rather
than a limit.

`web` draws a journey from the graph it holds, so its time follows the hops
drawn and what is upstream of them, not the jobs in the store. What grows
with the store is the first load. `BenchmarkJourneyYear` in
`internal/storesrc` times both against Postgres 18.6 in a container on the
same machine, on 2026-12-25, with Go 1.27.4, `CGO_ENABLED=0` and
`-trimpath`, and the store's statistics up to date. Each job is an Airflow
task run daily with a Spark application of the same name below it, and the
journey goes 20 hops upstream from a table, 21 hops in all:

| Jobs in the store | Runs kept | Milliseconds per load | Milliseconds per journey |
|---:|---|---:|---:|
| 20 | a week | 14.1, 9.7, 11.2 | 0.17, 0.15, 0.15 |
| 20 | a year | 24.4, 33.1, 26.3 | 0.13, 0.25, 0.15 |
| 100 | a year | 131.8, 94.1, 120.7 | 0.15, 0.13, 0.32 |
| 400 | a year | 383 | 0.26 |

Each figure is one run; the last row has a single one. By default a
store keeps 90 days of runs.

`BenchmarkOpenJourneys` times what 300 open journeys cost, by the same
graphs as below: 3 people at each of 100 journeys of 21 hops, one after the
other. Medians of three runs of the same build, for one event with its read
and all that it has drawn, and for one refresh of them all:

| Jobs | One event | One refresh |
|---:|---:|---:|
| 1,000 | 0.59 ms | 12.1 ms |
| 5,000 | 1.4 ms | 13.9 ms |

`BenchmarkDraw`, `BenchmarkLoad` and `BenchmarkApply` leave the store out.
Medians of three runs of the same build, with 42 runs a job:

| Jobs | A journey of 21 hops | An admin's list | Making the graph | Applying one event | Memory held a job |
|---:|---:|---:|---:|---:|---:|
| 100 | 0.12 ms | 0.03 ms | 2.2 ms | 0.02 ms | 3.7 KB |
| 1,000 | 0.10 ms | 0.22 ms | 22.8 ms | 0.02 ms | 3.5 KB |
| 5,000 | 0.11 ms | 1.62 ms | 106.6 ms | 0.02 ms | 3.4 KB |

The memory is that of the graph alone, for jobs that each read one table and
write another. A job scheduled by another, as all are here, is judged and
held twice, with that schedule and without. Plan for 4 MB for every 1,000
jobs, twice, since a reload holds two graphs, and for more where jobs name
many tables; `web` itself, its sessions and what it reads live come on top.
