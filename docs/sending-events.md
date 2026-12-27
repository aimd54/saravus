# Sending events from any tool

saravus draws a job once somebody tells it what the job reads and writes. A
tool with no OpenLineage integration can say so itself, with one HTTP request
when a run ends. This page has such a request and what to add to it.

Look first for an integration: [senders.md](senders.md) sets up Spark, Flink
and Airflow, [trino.md](trino.md) sets up Trino and Superset, and
[compatibility.md](compatibility.md) says what is known of other tools.

## The address and the token

Events go to `POST /api/v1/lineage` on `saravus intake`, one event in each
request, as `application/json`, not compressed.

Each request carries a bearer token: a JWT signed with RS256 or ES256, by an
issuer that intake's file lists under `senders`, for the audience given there.
There is no API key. Two kinds of token are accepted:

| The issuer's `kind` | The token | The job's team |
|---|---|---|
| `workload` | a Kubernetes ServiceAccount token | the one `ownership.workloads` gives for the ServiceAccount's namespace |
| `person` | one from an OpenID Connect provider, with a list of groups in `groupsClaim` | the one `ownership.personJobs` gives for the event's job namespace, which must be among the teams `ownership.people` gives for the groups |

A tool in Kubernetes mounts the first kind as
[senders.md](senders.md#the-token) shows. A tool elsewhere needs the second
kind, even when it is a program: the provider has to put groups in the token
it gives that program.

Tokens expire, so read the file again for each event.

## One event

This event says that a run of the job `load_customers` ended well, that it
read a table of a Postgres database, and that it wrote a table in a
warehouse. Save it as `event.json`:

```json
{
  "eventType": "COMPLETE",
  "eventTime": "2026-12-24T02:10:00Z",
  "producer": "https://git.internal/sales/load-customers",
  "schemaURL": "https://openlineage.io/spec/2-0-2/OpenLineage.json#/$defs/RunEvent",
  "run": {"runId": "01a2a5cb-93c0-7c1e-9d53-2f6a1b0c8e11"},
  "job": {"namespace": "team-sales", "name": "load_customers"},
  "inputs": [{"namespace": "postgres://crm.internal:5432", "name": "crm.public.customers"}],
  "outputs": [{"namespace": "s3://warehouse", "name": "lake/gold/customers"}]
}
```

Then send it:

```sh
curl --fail-with-body --max-time 10 \
  -H "Authorization: Bearer $(cat /var/run/secrets/saravus/token)" \
  -H 'Content-Type: application/json' \
  --data-binary @event.json \
  https://saravus-intake.internal/api/v1/lineage
```

Intake answers `{"status":"stored"}`. Sent again, the same event is answered
`{"status":"duplicate"}` and changes nothing, so a request whose answer was
lost can be repeated. A refusal is a JSON object that says why;
[architecture.md](architecture.md#intake) lists the answers. On 429 and 503,
wait for the seconds in `Retry-After` and send the event again.

On a machine that others use, they can read the token in curl's arguments.
Put the whole header in a file that only you can read, and give curl
`-H @file` instead.

| Field | What to put there |
|---|---|
| `eventType` | `COMPLETE`, `FAIL` or `ABORT` when a run ends, `START` when it begins |
| `eventTime` | when that happened, with a time zone. saravus goes by this time, not by when the event arrives |
| `producer` | a URI that names what sends the event |
| `runId` | a new UUID for each run, the same one in all events of that run |
| `job` | a namespace and a name that stay the same from run to run: a date or an ID in the name makes a new job each time |
| `inputs`, `outputs` | every dataset the run read and wrote |

The journey then has three hops: the source table, the job and the table it
wrote. The job is `unknown` until five of its runs have completed, since
nothing says yet how often it runs.

### When a run begins

One event at the end is enough. A `START` with the same `runId`, sent when
the run begins, adds how long runs last, shows a run that is under way, and
makes the job late when a run lasts far longer than usual. It may name the
datasets too.

Always send an event when a run fails. Without one saravus knows only that
no run completed, and says so when the next one is late.

## Names that meet

Two jobs are joined when one writes a dataset that the other reads **under
the same namespace and name**. Use the name that the other tools of your
stack send, or give both one name with `datasets.aliases` in intake's file.
The aliases of [saravus.example.yaml](saravus.example.yaml) turn the output
above into `lake.gold.customers` in `iceberg://lakehouse`, as they do for the
names Spark, Flink and Trino give their tables.

For a system that no other tool names yet, follow
[OpenLineage's conventions](https://github.com/OpenLineage/OpenLineage/blob/1.55.0/website/docs/spec/naming.md),
as the Postgres table above does. `ownership.datasets` gives a dataset its
team by the same names. One that no pattern covers is `unowned`.

## Facets that improve the result

A facet is an optional part of an event. These change what saravus shows:

| Facet | Where | What it changes |
|---|---|---|
| `jobType` | the job | `integration` is the word on the job's card, and what an entry of `links` selects jobs by. `processingType` `STREAMING` makes the job a stream, and any other value a batch job. `jobType` `DASHBOARD` makes it a dashboard |
| `outputStatistics` | `outputFacets` of an output | `rowCount` is shown as the rows written. When several jobs write a table, those that report rows are the ones that say when it was written |
| `errorMessage` | the run, on `FAIL` | `message` is the reason shown on the failed job and in its history. Without it the card says that the run gave none. The arguments of a `spark-submit` command that Airflow quotes are left out |
| `parent` | the run | names the run that started this one. A failed run without a message shows its parent's, and a run that Airflow started is judged by Airflow's schedule |

Without `jobType` a job is a batch job, and its card says `BATCH`.

This is the next night's run, with three of them:

```json
{
  "eventType": "COMPLETE",
  "eventTime": "2026-12-25T02:11:30Z",
  "producer": "https://git.internal/sales/load-customers",
  "schemaURL": "https://openlineage.io/spec/2-0-2/OpenLineage.json#/$defs/RunEvent",
  "run": {
    "runId": "01a2aaf1-e020-7f02-8a64-5b1c9e7d3a22",
    "facets": {
      "parent": {
        "_producer": "https://git.internal/sales/load-customers",
        "_schemaURL": "https://openlineage.io/spec/facets/1-2-0/ParentRunFacet.json#/$defs/ParentRunFacet",
        "run": {"runId": "01a2aaed-2d00-7a4b-b2d8-3e9f60a1c733"},
        "job": {"namespace": "team-sales", "name": "nightly"}
      }
    }
  },
  "job": {
    "namespace": "team-sales",
    "name": "load_customers",
    "facets": {
      "jobType": {
        "_producer": "https://git.internal/sales/load-customers",
        "_schemaURL": "https://openlineage.io/spec/facets/2-0-4/JobTypeJobFacet.json#/$defs/JobTypeJobFacet",
        "processingType": "BATCH",
        "integration": "LOADER"
      }
    }
  },
  "inputs": [{"namespace": "postgres://crm.internal:5432", "name": "crm.public.customers"}],
  "outputs": [
    {
      "namespace": "s3://warehouse",
      "name": "lake/gold/customers",
      "outputFacets": {
        "outputStatistics": {
          "_producer": "https://git.internal/sales/load-customers",
          "_schemaURL": "https://openlineage.io/spec/facets/1-0-2/OutputStatisticsOutputDatasetFacet.json#/$defs/OutputStatisticsOutputDatasetFacet",
          "rowCount": 48210
        }
      }
    }
  ]
}
```

And this is one that failed:

```json
{
  "eventType": "FAIL",
  "eventTime": "2026-12-26T02:01:12Z",
  "producer": "https://git.internal/sales/load-customers",
  "schemaURL": "https://openlineage.io/spec/2-0-2/OpenLineage.json#/$defs/RunEvent",
  "run": {
    "runId": "01a2b014-7b30-7b6d-9c17-7d2e0f8a4b44",
    "facets": {
      "errorMessage": {
        "_producer": "https://git.internal/sales/load-customers",
        "_schemaURL": "https://openlineage.io/spec/facets/1-0-1/ErrorMessageRunFacet.json#/$defs/ErrorMessageRunFacet",
        "message": "crm.internal: connection refused",
        "programmingLanguage": "PYTHON"
      }
    }
  },
  "job": {"namespace": "team-sales", "name": "load_customers"},
  "outputs": [{"namespace": "s3://warehouse", "name": "lake/gold/customers"}]
}
```

- Every facet needs `_producer` and `_schemaURL`, or intake refuses the event.
  A facet whose own fields have the wrong type is dropped, and the rest of the
  event is kept: intake logs its name.
- An error message can hold data, and everyone who sees the job in full can
  read it.
- `nominalTime`, a run's schedule, counts only when `integration` is
  `AIRFLOW`. Any other batch job is expected again after the usual time
  between its runs.
- The ID an engine gives a run fills `{{run.engineID}}` in
  [links](links.md) only for Airflow, Flink, Spark and Trino. For another
  tool, use `{{run.id}}` or `{{job.name}}`.
- Schemas, column lineage and `symlinks` are not shown or used. They stay in
  the stored event, which is kept for 14 days unless `retention.rawEventsDays`
  says otherwise.

## Streams, queues and dashboards

- **A stream** sends `START` with `processingType` `STREAMING` and its
  datasets, and nothing more until it stops. Its state comes from metrics, so
  a label of theirs has to hold the job's name:
  [saravus.example.yaml](saravus.example.yaml) shows the queries.
- **A queue or topic** is a dataset like any other. If its namespace does not
  start with `kafka://`, say in web's file that it is a topic, as
  [compatibility.md](compatibility.md#message-brokers) explains.
- **A dashboard** sends `COMPLETE` with `jobType` `DASHBOARD` when somebody
  views it, and the tables it read as `inputs`.
  [dashboard.json](../internal/fixtures/synthetic/dashboard.json) is such an
  event.

## From a program

OpenLineage's Java and Python clients build and send these events. The
token providers of [senders.md](senders.md) work with both: each is a class
that the client loads by name, and it reads the token's file for every event.
Leave the client's compression off.

Events kept in files are sent with `saravus replay`, which reads one event
from a `.json` file and one from each line of an `.ndjson` file:

```sh
saravus replay --target https://saravus-intake.internal \
  --token-file /var/run/secrets/saravus/token event.json
```
