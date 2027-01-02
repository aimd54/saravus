<!-- markdownlint-disable MD033 MD041 -->
<img align="right" src="docs/assets/mark-light.svg#gh-light-mode-only" alt="" width="56" height="56">
<img align="right" src="docs/assets/mark-dark.svg#gh-dark-mode-only" alt="" width="56" height="56">
<!-- markdownlint-enable MD033 MD041 -->

# saravus

**Follow a dashboard back to its sources, and see where the data stopped.**

![Three tables, one of them fed by a Kafka topic and a Flink job, lead to the
job daily-revenue, which feeds a table and a dashboard. The job fails at 02:14:
the table turns late, and both are marked at risk with an arrow back to the
cause.](docs/assets/journey-light.svg#gh-light-mode-only)
![Three tables, one of them fed by a Kafka topic and a Flink job, lead to the
job daily-revenue, which feeds a table and a dashboard. The job fails at 02:14:
the table turns late, and both are marked at risk with an arrow back to the
cause.](docs/assets/journey-dark.svg#gh-dark-mode-only)

saravus draws the journey of data through a lakehouse, live: topics, stream
jobs, tables, batch jobs and dashboards, each with its current state. It works
with tools that send [OpenLineage](https://openlineage.io) events.

## Try it

The demo runs over invented journeys, with no cluster and no database:

```bash
docker run --rm -p 127.0.0.1:8080:8080 ghcr.io/aimd54/saravus:0.3.0 \
  demo --addr 0.0.0.0:8080 --step 1
```

Open <http://127.0.0.1:8080>, choose the dashboard *Daily revenue*, and unfold
the job that failed:

![The journey of the dashboard Daily revenue. The job daily-revenue is
unfolded: it failed at 02:14 on its third attempt, out of memory. Its last 14
runs, its schedule and links to Airflow, Spark History and Grafana are on the
card.](docs/assets/incident-light.png#gh-light-mode-only)
![The journey of the dashboard Daily revenue. The job daily-revenue is
unfolded: it failed at 02:14 on its third attempt, out of memory. Its last 14
runs, its schedule and links to Airflow, Spark History and Grafana are on the
card.](docs/assets/incident-dark.png#gh-dark-mode-only)

The story moves on: about a minute later the job is run again and passes. Add
`--advance=false` to stay on the failure. Without Docker, run
`saravus demo --step 1` with the binary of a
[release](https://github.com/aimd54/saravus/releases), or `make build` and
`./bin/saravus demo --step 1` in a checkout.

## Reading a journey

| A card says | When |
|---|---|
| **ok** | There is evidence for it: a run that passed, a recent checkpoint, a write on time |
| **late** | Something was due and has not come. For most jobs and tables, the usual time is learned from past runs or writes |
| **failed** | The last run failed. The card gives the reason the tool sent |
| **unknown** | There is not enough evidence. The card says what is missing |
| **at risk** | Something upstream is late or failed. The arrow leads to it |

With a login set up, people see their own teams' part of a journey in full.
Another team's table that their jobs read or write shows its name and team, and
anything further is a box that names only the team.

## What it connects to

| Source | What it gives | Needed |
|---|---|---|
| OpenLineage events, from Spark, Flink, Airflow or [your own tool](docs/sending-events.md) | The path, and the state of batch jobs | yes |
| [`saravus relay`](docs/trino.md), beside Trino | What Trino's queries read and write, and the Superset dashboards behind them | no |
| A Prometheus-compatible API | Checkpoints, topic lag and alerts | no |
| An Iceberg REST catalog | When each table was last written | no |
| An OpenID Connect provider | Who is looking, and their teams | no |

[Compatibility](docs/compatibility.md) lists the versions that were tested, and
what should work or cannot.

## Beside other tools

Other open-source projects read OpenLineage events too, and answer other
questions:

| Project | What it is for |
|---|---|
| [Marquez](https://marquezproject.ai) | Keeping the history of jobs, datasets and runs behind an API, with column lineage. The reference implementation of OpenLineage |
| [DataHub](https://datahub.com), [OpenMetadata](https://open-metadata.org) | A catalog of the whole platform: search, owners, governance and data quality, with lineage and run history from many connectors |
| saravus | The state of each hop behind one dashboard, now: what failed, what is late, and what is at risk downstream |

saravus has no catalog, runs no data quality tests, does not show column
lineage and notifies nobody. A platform that needs those can run it beside one
of the others: OpenLineage's Java and Python clients have a `composite`
transport that sends each event to several places. Spark, Flink and Airflow
were run with it, sending to saravus and to Marquez, with each of the two
stopped in turn: [the settings](docs/senders.md#sending-to-another-tool-as-well)
keep a failure of one from losing events for the other.

## Run it on your data

saravus is one binary and a Postgres database, 16 or later. `saravus intake`
receives the events, and `saravus web` serves the interface. Without a login,
`web` shows everything to whoever can reach it, so it listens on loopback by
default.

1. [Install it](docs/install.md) in Kubernetes with the Helm chart.
2. [Set up the senders](docs/senders.md): Spark, Flink and Airflow, then
   [Trino and Superset](docs/trino.md).
3. [Link the cards](docs/links.md) to the tools that hold the details.
4. [Operate it](docs/operate.md): upgrades, backups, and
   [metrics and alerts](docs/metrics.md) about saravus itself.

Every setting is in [saravus.example.yaml](docs/saravus.example.yaml).

## Status

Early: settings and the API can still change between 0.x versions. The
connections are tested against recordings of the real tools. In a short live
trial, the tools themselves sent the events of one journey, from a Kafka topic
to a Superset dashboard. No production platform has run saravus yet.

## More

[Architecture](docs/architecture.md) |
[Decision records](docs/adr/README.md) |
[Contributing](CONTRIBUTING.md) |
[Security](SECURITY.md) |
[AGPL-3.0 licence](LICENSING.md)

Saravus is the Roman name of the Saar, the longest stream feeding the Moselle;
its Celtic root means "to flow". The project is independent and personal,
unaffiliated with any company or organization, and built from cited public
sources.

Apache, Apache Airflow, Apache Flink, Apache Iceberg, Apache Kafka, Apache
Spark and Apache Superset are trademarks of the Apache Software Foundation.
