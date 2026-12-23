# Recorded Trino events

What Trino 484 sent through its HTTP event listener while its users
wrote, read and failed, with password authentication and groups from a
file. The clients are Trino's own, an Airflow 3.4.1 task and Superset
6.1.0. `make characterize-trino` makes these files; edit nothing here by
hand.

- `http/<case>/`: each request as the recorder received it.
  `NNNN-trino.json` is Trino's body, byte for byte, and
  `NNNN-airflow.json` is an OpenLineage event of Airflow's own;
  `.meta.json` describes the request. `NNNN` is the arrival order, with
  gaps where the harness prepared its tables.
- `log/`: what the client was told, for the cases that have to show it,
  and `mutator.jsonl`: what Superset's connection mutator could read at
  each of its calls.
- `manifest.json`: the pins they were made with and each file's SHA-256.

`make check` fails if a file differs from the manifest or the manifest
from the pins, which are `hack/characterize/listener/pins.env` and the
shared ones that `run.sh` names in `USED_PINS`.

## The setup

One Trino node with the Iceberg connector, on a metastore and a
warehouse kept in files. `alice` is in `team-sales`, `bruno` in
`team-sales` and `team-ops`, `chloe` and `superset` in no group,
`airflow` in `team-sales`. Only `superset` may impersonate others. The
listener has `log-created` and `log-completed` on, and its defaults
otherwise.

## The cases

| Case | Queries | What the completed event says |
|---|---|---|
| `create-table`, `create-view` | One each | An output and no input; a view's base table is in `metadata.tables` |
| `create-table-quoted-name` | The name `"Daily.2026 ""x"""` | `table` is `daily.2026 "x"` |
| `ctas` | `CREATE TABLE AS` | Input and output |
| `insert-one-team`, `insert-two-teams`, `insert-no-team` | One insert, by alice, bruno and chloe | One, two and no `groups` |
| `insert-through-view` | An insert reading a view | The input is the base table; the view is in `metadata.tables` only |
| `insert-twice` | The same insert, twice | Two query IDs |
| `insert-fails-then-succeeds` | A division by zero, then the insert | `FAILED` with the output, then `FINISHED` |
| `merge` | `MERGE` | The target is an input too |
| `delete-all` | `DELETE` of every row | An output and no input |
| `missing-source`, `missing-target`, `missing-column`, `syntax-error` | An insert each | `FAILED`, with neither input nor output |
| `impersonation-allowed` | superset writing as alice | `user` alice, `principal` superset, alice's groups |
| `refused-impersonation` | alice claiming to be bruno | `FAILED`, `user` bruno, `principal` alice, bruno's groups |
| `select-untagged` | A read | An input and no output |
| `airflow` | One task, failing at its first try | The two inserts, and Airflow's own events |
| `superset-dashboard` | A dashboard's two charts | The tag `superset.dashboard=1` |
| `superset-dashboard-worker` | The same, loaded by a Celery worker | The same tag |
| `superset-chart-alone` | A chart opened outside a dashboard | No tag |
| `superset-sqllab` | A query from SQL Lab | No tag |
| `superset-mutator-guarded` | The dashboard, with an exception inside the snippet | No tag; the charts load |

`log/superset-mutator-raises.json` has no case beside it: with a mutator
that raises, both charts answered 500 and no query reached Trino.

## Airflow reports the same write itself

With its OpenLineage provider on, Airflow sent START and FAIL, then START
and COMPLETE, for the job `team-sales/load_daily.insert_daily`, naming
the output `lake.sales.daily` in `trino://trino:8443`. Trino's events
tell of the same two inserts. A job built from Trino's events under any
other name is therefore a second job for the same write.

The two can be matched by the client info, a JSON string with `dag_id`,
`task_id`, `dag_run_id`, `try_number`, `logical_date` and `dag_owner`.
Airflow's events name the Trino query only in the text of a failure.

For each try, Airflow's provider also ran four queries on
`information_schema`, two before the insert and two after. The first two
carry a client info whose values are all empty strings.

## Superset's tags

`hack/characterize/listener/superset/dashboard_tags.py` is the
`DB_CONNECTION_MUTATOR` used, and `check_dashboard_tags.py` its checks.
The pages were opened in a browser, so the requests are the interface's
own; SQL Lab's query was sent from its page by a script.

- The dashboard's ID is `form_data.dashboardId` in the body of the
  chart's request. The browser sends it, so it can be forged.
- A Celery worker has no request, and the mutator's `source` is null.
  Superset's task puts the request's body in `flask.g.form_data`, and the
  ID is there.
- An exception in the mutator fails the person's chart. A `try` around
  the whole body prevents that, and the query goes out untagged.
- Superset calls the mutator several times per chart, and also for
  queries of its own.

## Reading these events

- **Types and order.** Two events per query: created, then completed,
  with no field that names the type. Only a completed event has
  `ioMetadata`. Here a query's two events always came in order, but the
  listener sends without waiting for the previous answer, so nothing
  guarantees it. Events of concurrent queries interleave.
- **Size.** Created events take about 1 kB. Completed ones go from 4 kB
  for a refused statement to over 500 kB for a merge of a few rows, most
  of it in `metadata.payload` and `statistics`.
- **Retries.** `http-event-listener.connect-retry-count` is 0 by default:
  an event sent while the receiver is down is lost, which the harness
  checks. By its source, a retry follows a failed connection, a 408, a
  429 or a 5xx; `Retry-After` is not read, and the waits come from
  `connect-retry-delay` (1s), `connect-backoff-base` (2) and
  `connect-max-delay` (1m). Any other 4xx counts as delivered.
- **Starting up.** Trino can answer a query before its listener is
  loaded; that query's created event, or both, are never sent.
- **Deduplicating.** `metadata.queryId` is unique to one execution, in
  both of its events. The same statement run again has another.
- **The table written** is `ioMetadata.output`, in `catalogName`,
  `schema` and `table`. Names are lower case and unquoted, and may hold
  dots, spaces and quotes, so joining them with dots is ambiguous. DDL
  has an output too: `context.queryType` is `DATA_DEFINITION`. Columns
  and `connectorOutputMetadata` can be missing from it.
- **The tables read** are `ioMetadata.inputs`, base tables only. They
  include `information_schema` and hidden tables such as
  `daily$files`.
- **Success or failure.** `metadata.queryState` is `FINISHED` or
  `FAILED`; `failureInfo` is there only on a failure, with
  `errorCode.name`. A read its client stopped is also `FAILED`, with
  `USER_CANCELED`: Superset does this when it has the rows it wants.
- **Who.** `context.user` is proven only if the query was let in. On a
  refused impersonation it is the name claimed, with that user's groups;
  `context.principal` is who authenticated.
- **Times.** `createTime`, `executionStartTime` and `endTime` are in UTC,
  with a `Z` and up to nine decimals. `context.timezone` is the
  session's. Durations in `statistics` are in seconds.
- **Fields that can be absent.** `ioMetadata.output`, `failureInfo`,
  `selectColumnsLineageInfo`; in `metadata`, `updateType`, `plan`,
  `jsonPlan`, `payload` and `transactionId`; in `context`, `queryType`,
  `clientInfo`, `catalog`, `schema`, `userAgent`, `remoteClientAddress`
  and `resourceGroupId`. `groups` and `clientTags` are empty lists rather
  than absent.
- **Query text.** `metadata.query` holds the SQL, literals included.
  Python's client can wrap a statement as `EXECUTE IMMEDIATE '...'`;
  `queryType` is then that of the statement inside.
