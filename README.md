<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/mark-dark.svg">
    <img src="docs/assets/mark-light.svg" alt="" width="64" height="64">
  </picture>
</p>

# saravus

saravus shows the journey of data through a lakehouse, live. Pick a
dashboard or a table and see every hop back to its sources (topics,
stream jobs, tables, batch jobs, the BI layer), each with its current
state: whether the topic is lagging, whether the checkpoint advanced,
when the table was last written, whether last night's run passed. The
path comes from OpenLineage; the state comes from run events, metrics,
alerts and the table catalog.

It works on any stack that emits OpenLineage and exposes a
Prometheus-compatible query API.

## Status

Under construction. There is no release yet. The interface runs over
scripted journeys without a cluster:

    make build
    ./bin/saravus demo

then open <http://127.0.0.1:8080>.

`make image` builds a container image of the same binary, for Docker. No
image is published yet. It has no default role, and a container has to
listen on every address for its port to be reached:

    make image
    docker run --rm -p 127.0.0.1:8080:8080 saravus:dev demo --addr 0.0.0.0:8080

`saravus intake` receives OpenLineage events from senders presenting a
token from a trusted issuer, and `saravus web` draws the recorded
journeys. Both need Postgres 16 or later (`SARAVUS_DATABASE_URL`), and
intake reads the configuration described in
[docs/saravus.example.yaml](docs/saravus.example.yaml). Batch jobs,
tables and dashboards are judged from their recorded runs. Given a
metrics API and an Iceberg REST catalog in the same file, `web` also
judges streams, topics and tables by what those answer while a journey
is open.

With a `login` section in that file, `web` logs people in through an
OpenID Connect provider and shows each person what their teams may see.
Without one it shows everything, so it listens on loopback by default.

[docs/compatibility.md](docs/compatibility.md) says which tools were tested,
at which versions, and which should work or cannot.

[docs/senders.md](docs/senders.md) sets up Spark, Flink and Airflow to send
their events with a token that is renewed, and
[docs/sending-events.md](docs/sending-events.md) shows how to send events
from any other tool.

`saravus relay` runs beside Trino and sends what its queries read and
write, with the Superset dashboards behind them;
[docs/trino.md](docs/trino.md) says how to set it up.

With a `links` section in the configuration, cards link to the tools that
hold a hop's details, such as Airflow and Flink;
[docs/links.md](docs/links.md) says how to write one.

With `--metrics-addr`, `intake`, `web` and `relay` serve Prometheus
metrics of themselves on a second address;
[docs/metrics.md](docs/metrics.md) lists them, with alert rules and what to
do when one fires.

`charts/saravus` is a Helm chart for `intake` and `web` in Kubernetes.
[docs/install.md](docs/install.md) installs it, and
[docs/operate.md](docs/operate.md) covers upgrades, backups and what to watch.

See [docs/architecture.md](docs/architecture.md) for how it fits
together.

## About

saravus is an independent personal project, unaffiliated with any
company or organization, built from cited public sources.

The name is the Roman name of the Saar, the longest stream feeding the
Moselle; its Celtic root means "to flow".

Apache, Apache Airflow, Apache Flink, Apache Iceberg, Apache Kafka,
Apache Spark and Apache Superset are trademarks of the Apache Software
Foundation.

## Licence

Apache License 2.0; see [LICENSE](LICENSE).
