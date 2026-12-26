# Compatibility

saravus asks for four things, none of them tied to one product: OpenLineage
events, a Prometheus-compatible API, an Iceberg REST catalog and an OpenID
Connect provider. Only the events are required. This page says which tools
were tested, which should work and why, and which cannot today.

- **Tested**: a recording or a test in this repository proves it, at the
  version given, and the page names it. No other version was run.
- **Should work**: the tool follows a standard that saravus reads. Nobody has
  run it with saravus.
- **Not supported**: saravus has no code for it.

## What each part of a journey needs

| Part | Needs | Without it |
|---|---|---|
| A job, and its edges | OpenLineage events that name the job, its `inputs` and its `outputs` | It is not drawn: saravus reads no query log, no code and no scheduler |
| One path through several tools | Each dataset under one name in all of them, by `datasets.aliases` if need be | The path stops where the name changes, and the table is drawn twice |
| A batch job's state | An event for each run that ends, `COMPLETE`, `FAIL` or `ABORT` | `unknown`. It stays so until 5 runs have completed, unless the last one failed |
| When a batch job is due | Airflow's schedule, or runs at regular intervals | `unknown`, and never late |
| A stream's state | A `START` with `processingType` `STREAMING`, then a metric of its last checkpoint | `unknown` while it runs, unless an alert names it. `failed` once an event says that it failed or was aborted |
| A topic's state | The lag of each stream that reads it, from the metrics API | `unknown` |
| A table's last write | An Iceberg REST catalog that knows the table | The table is judged by its writers' runs alone. One written only by a stream that runs is `unknown`, and a write that no event tells of is not seen |
| Another team's table | The same catalog | `unknown`: its writers' runs are not used |
| A dashboard | An event for each view, with `jobType` `DASHBOARD` | It is not drawn |
| Each person's own view | An OpenID Connect provider that lists a person's groups | Whoever reaches `web` sees everything |

[sending-events.md](sending-events.md) shows the events, and
[saravus.example.yaml](saravus.example.yaml) every setting.

## Tested

| Tool | Version | What was run | Proof |
|---|---|---|---|
| Apache Flink | 2.3.1, with OpenLineage 1.55.0 | A SQL job from Kafka to Iceberg; jobs that were cancelled, failed and finished | `internal/fixtures/recorded`, `internal/fixtures/ends`; `TestTheRecordingThroughIntake`, `TestHowFlinksJobsEnd` |
| Apache Spark | 4.1.3, with OpenLineage 1.55.0 | A PySpark job that reads and writes Iceberg tables, and fails once | `internal/fixtures/recorded`; `TestTheRecordingThroughIntake` |
| Apache Airflow | 3.4.1, with its OpenLineage provider 2.21.2 | A daily DAG that starts the Spark job: scheduled, by hand, and failing | `internal/fixtures/recorded`; `TestTheRecordingThroughIntake` |
| Trino | 484, through `saravus relay` | Writes, failures and refused users, with password authentication | `internal/fixtures/listener`; `TestWhatEachRecordingBecomes` |
| Apache Superset | 6.1.0, on Trino 484 | A dashboard's charts, from the web process and from a Celery worker | `internal/fixtures/listener`; `TestADashboardsRecordedLoadIsOneJob` |
| Apache Kafka | 4.4.0 | The topic that Flink's events name. saravus asks the broker nothing | `internal/fixtures/recorded`; `TestTheRecordingThroughIntake` |
| VictoriaMetrics, vmalert | 1.158.0 | The queries about a Flink job: checkpoints, lag, numbers and alerts | `internal/fixtures/answers`; `TestAStreamIsAskedByItsMetricName`, `TestOnlyFiringAlertsCount` |
| Apache Polaris | built from commit 87adc3c | The snapshots of a table written by Flink with Iceberg 1.12.0 | `internal/fixtures/answers`; `TestEveryWriteInTheLogIsKeptInOrder` |
| Keycloak | 26.8.3 | What it answers to a login, a refresh and a token exchange made by the harness. `web`'s own login is tested against a stand-in | `internal/fixtures/identity`; `TestAnExchangeGivesOneAudience`, `TestARefreshCarriesTheGroupsOfTheMoment` |
| PostgreSQL | 18.6 | saravus's own database | `make test-postgres` |
| Kubernetes | 1.37.0 | The Helm chart, and ServiceAccount tokens from intake's senders | `make chart-e2e` |

The versions are those of the pins that the recordings and tests run with, and
a test compares them. [characterization.md](characterization.md) lists what
Flink, Spark, Airflow and Trino were recorded sending. [senders.md](senders.md)
and [trino.md](trino.md) set these tools up, and mark what was not run.

Trino has an OpenLineage listener of its own, and its events were recorded
too. It names a job after each query's ID, so no job there has a second run,
and none is ever due. `saravus relay` names a job after the user and the table
or the Airflow task, and is what [trino.md](trino.md) sets up.

## Should work

- **Another version of a tested tool.** Its events have to pass the schema of
  OpenLineage 2-0-2, which intake checks. Names can change between versions:
  look at the datasets of its first events, and at the aliases.
- **dbt, through OpenLineage's `dbt-ol`.** Read in the source at 1.55.0, not
  run: it reports batch jobs of the integration `DBT`, through OpenLineage's
  Python client, which loads `saravus_openlineage.py` by name as it does for
  Airflow. Its datasets carry the names of the warehouse dbt writes to, so
  they need an alias to meet those of other engines.
- **Any other tool with an OpenLineage integration**, if it can send over HTTP
  with a token that is renewed. OpenLineage's Java and Python clients can,
  with the token providers of [senders.md](senders.md).
- **A tool without one**, if something can send its events:
  [sending-events.md](sending-events.md).
- **Prometheus, and other APIs compatible with it.** saravus sends each query
  as a `POST` to `/api/v1/query` below `metrics.url` and reads an instant
  vector. The queries are yours, so any stream engine will do if its metrics
  carry a label with the job's name or team. A query has no placeholder for
  anything else.
- **Another Iceberg REST catalog.** saravus asks `/v1/config` for the
  warehouse, then loads the table with `snapshots=all`, and uses the snapshot
  log and each snapshot's `operation`. The writer is matched to a job by
  `flink.job-id` in the snapshot's summary, so only for Flink; for another
  engine the card gives its `engine-name`.
- **Another OpenID Connect provider.** `web` needs a discovery document, the
  authorization code flow with PKCE, an ID token signed with RS256 or ES256,
  and the person's groups as a list in that token. Beside a login, metrics
  and the catalog are asked with the person's own token, so the provider must
  also exchange tokens (RFC 8693) for the `audience` and the `scope` in the
  file. Without that exchange the login works, streams and topics are
  `unknown`, and tables are judged by their writers' runs.
- **PostgreSQL 16 and 17.** 16 is the oldest version saravus is written for.
  `make test-postgres` passed by hand on 16.16 on 2026-12-26, and runs 18.6
  otherwise.

## Message brokers

saravus never connects to a broker, Kafka included. A topic or a queue is on a
journey because a job's events name it as an input or an output. What saravus
says of it comes from those events and from the metrics of the streams that
read it.

A dataset is drawn as a topic when its namespace starts with `kafka://`, and
as a table otherwise. For any other broker, say so in web's file
([ADR-0033](adr/0033-dataset-kinds-from-the-configuration.md)):

```yaml
datasets:
  kinds:
    - match: amqp://rabbitmq\.internal:5672/.*
      kind: topic
      label: RABBITMQ QUEUE
```

| | Without an entry | With one |
|---|---|---|
| The card | `TABLE` | `RABBITMQ QUEUE`, drawn as a topic |
| Its state | that of a table: by the runs of the jobs writing it, `unknown` when there are none | that of a topic: `ok` when the lag of every stream reading it was read, otherwise `unknown` |

`TestConfiguredKindsDecideWhatRecordedDatasetsAre` proves both columns.

| Broker | Namespace in the events | Needs an entry |
|---|---|---|
| Kafka | `kafka://host:port` (recorded from Flink) | no |
| A broker that Kafka's clients can use | the same, when the engine reads it as Kafka | only for another label |
| Google Pub/Sub | `pubsub`, by OpenLineage's conventions | yes |
| Amazon Kinesis | differs between OpenLineage's integrations for Flink and Spark, as ADR-0033 says | yes, and an alias if both name one stream |
| RabbitMQ, Pulsar and others | OpenLineage has no convention: what your sender writes | yes |

The namespaces of Pub/Sub and Kinesis were read in OpenLineage 1.55.0; no
event of theirs was recorded. Whether an engine names a queue at all depends
on its integration and connector. If its events leave the queue out,
send them yourself.

What is not read, for any broker:

- **The state of the broker**: whether it is up, its partitions, consumers,
  retention or dead letters. A topic is never late or failed, only `ok` or
  `unknown`, and `ok` means that the lag was read, not that it is small.
- **The lag as the broker counts it.** `metrics.topics.lag` is one query for
  every topic, asked for each stream that reads the topic, with the stream's
  name and team. It has no placeholder for the topic or the queue, so a metric
  that carries only a queue's name cannot answer it. The consumers' metrics
  can, as Flink's do.
- **The lag of batch jobs**: a topic that only batch jobs read is `unknown`.
- **The share of each topic**: with a query such as the example's, a stream
  that reads two topics shows its whole lag on both.

## Not supported

- **Tools that send no events, when nothing can send them instead.** saravus
  reads no SQL, query history or scheduler, and does not scan a warehouse.
- **Events by another way than one HTTP request each.** Intake reads no Kafka
  topic and no batch, and refuses a compressed body. `saravus replay` sends
  events kept in files.
- **API keys, passwords and client certificates for senders.** Intake accepts
  signed tokens of the issuers in its file
  ([sending-events.md](sending-events.md#the-address-and-the-token)).
- **Superset on another database than Trino, and other dashboard tools**,
  unless something sends an event for each view.
- **Trino without authentication.** The relay runs beside it, and lineage can
  then be written in anybody's name: see [trino.md](trino.md).
- **Schedules of other tools than Airflow.** Their jobs are expected again
  after the usual time between runs.
- **A metrics API or a catalog that wants more than a bearer token**, such as
  a signed request or a header that names a tenant. saravus does not fetch a
  token for a catalog either, except by exchange beside a login.
- **Tables whose catalog has no Iceberg REST API**, Delta Lake and Hudi tables
  among them. Their jobs are drawn, and the tables are judged by their
  writers' runs.
- **Another database than PostgreSQL** for saravus itself.
