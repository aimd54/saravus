# Links to other tools

An unfolded card can lead to the tools that hold a hop's details: an Airflow
task, a running Flink job, a dashboard. saravus does not know where those
tools are, so the `links` section of the configuration says it. Without that
section no card has such a link. [ADR-0031](adr/0031-links-to-other-tools.md)
gives the reasons.

## An entry

    links:
      - label: Airflow
        integration: AIRFLOW
        match: '[^/]+/([^.]+)\.(.+)'
        url: https://airflow.internal/dags/$1/tasks/$2

| Key | Meaning |
|---|---|
| `label` | The words shown on the card. |
| `integration` | The jobs the entry is for, by the integration their events name: `AIRFLOW`, `FLINK`, `SPARK`, `TRINO`, `SUPERSET` or another. Without it the entry is for datasets, topics included. |
| `match` | A regular expression that covers a hop's whole `namespace/name`, for a dataset after aliases. Without it every such hop is covered. |
| `url` | The address, with `$1` and so on taken from `match`, and placeholders. `$$` is a dollar sign, and `${1}_x` is group 1 followed by `_x`. |

Every entry that covers a hop gives it a link, in the order of the file.
`web` reads the section at start.

## Placeholders

| For | Placeholder | Value |
|---|---|---|
| A job | `{{job.name}}`, `{{job.namespace}}` | its name and namespace in lineage |
| | `{{run.id}}` | the OpenLineage ID of its last run |
| | `{{run.engineID}}` | the ID its engine gave its last run: a Flink job's, a Spark application's, an Airflow DAG run's or a Trino query's |
| A dataset | `{{dataset.name}}`, `{{dataset.namespace}}` | its name and namespace, after aliases |
| Both | `{{team}}` | the team that owns it |

`{{run.engineID}}` is empty until an event of the last run gives the ID.
It is empty too when the last run and the job's latest event come from two
engines: an Airflow DAG and the Spark application one of its tasks starts can
share one name, and are then one job.

A placeholder of the other kind, or an unknown one, is refused at start.

A value is always one piece of the address: every character outside
`A-Z a-z 0-9 - _ . ~` is percent-encoded, a slash included. A hop has no
link from an entry when a value is missing or empty, is `.` or `..`, or makes
the address longer than 2,048 bytes.

An encoded slash is safe in the browser, but a proxy in front of the tool may
decode it. A job named `../../admin` could then lead to another page of the
same host. Behind such a proxy, take the value from a narrow `match` that
allows only the characters your names have, such as
`[^/]+/([A-Za-z0-9_-]+)`, in place of `{{job.name}}`.

## Addresses

An address uses `https`, or `http` when the tool is on the same machine as
the browser (`localhost`, `127.0.0.1` or `[::1]`). Its scheme, host and port
are written out, with no user or password: neither a placeholder nor a group
may stand there, so no name decides where a link goes. `web` and `intake` do
not start otherwise. The interface checks the scheme again and leaves out a
link it would not open.

An address that an engine sends in its events, such as the `log_url` of an
Airflow task, is never used.

## Who sees a link

Only people who see the hop in full: those in its team, and administrators.
A dataset of another team beside one's own jobs, and a box, have none.
A link gives no right in the tool it leads to, which asks for its own login
and applies its own rules. Following one tells that tool which hop was
looked at, and not from which journey.

## Addresses of common tools

Each path below was read in the source of the version named, on 2026-12-25.
Another version may have others.

| Tool | Page | Path |
|---|---|---|
| Airflow 3.4.1 | a DAG | `/dags/<DAG ID>` |
| | a task | `/dags/<DAG ID>/tasks/<task ID>` |
| | a DAG run | `/dags/<DAG ID>/runs/<run ID>` |
| | a task in a DAG run | `/dags/<DAG ID>/runs/<run ID>/tasks/<task ID>` |
| Flink 2.3.1 | a job that runs | `/#/job/running/<job ID>/overview` |
| Spark 4.1.3's history server | an application | `/history/<application ID>/` |
| Trino 484 | a query | `/ui/#/queries/<query ID>` |
| Superset 6.1.0 | a dashboard | `/superset/dashboard/<dashboard ID>/` |

- **Airflow** names a task's job `<DAG ID>.<task ID>`, and both IDs may hold
  dots. The entries of [saravus.example.yaml](saravus.example.yaml) take the
  first dot as the end of the DAG's ID. Give a DAG with a dot in its ID a
  pattern of its own, and keep it out of the others: an entry that covers it
  gives it a link too.
- **Flink** gives a new job ID each time a job is submitted, and the link
  follows the last run.
- **Spark** gives the application's ID when it starts, and each job of the
  application links to it. The history server lists an application once its
  event log is there.
- **Trino**'s own OpenLineage listener names each query a job of its own, and
  `saravus relay` sends the ID of each query with its job. By default
  Trino keeps the last 100 queries, and each for at least 15 minutes; the
  page of an older one is gone.
- **Superset**'s dashboards are recorded by `saravus relay`
  ([trino.md](trino.md)), which names them `12` or `Revenue (12)`.
