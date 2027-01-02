# Setting up senders

A sender is an engine that reports what it reads and writes to
`saravus intake`. Each one sends OpenLineage events over HTTP with a
Kubernetes ServiceAccount token, which the kubelet renews on disk while
the engine runs. OpenLineage's clients have no token provider that reads a
file, but load one by class name, so this repository has two:

| Engine | File | Class |
|---|---|---|
| Spark, Flink | `saravus-openlineage.jar` | `io.github.aimd54.saravus.openlineage.FileTokenProvider` |
| Airflow | `saravus_openlineage.py` | `saravus_openlineage.FileTokenProvider` |

Trino and Superset send through `saravus relay`, which
[docs/trino.md](trino.md) sets up. [sending-events.md](sending-events.md) is
for a tool that has no integration, and [compatibility.md](compatibility.md)
says what is known of each tool.

Both read the file that `auth.tokenFile` names for every event, so a
renewed token is used at once and no engine has to restart. Each
[release](https://github.com/aimd54/saravus/releases) has both files. In a
checkout, `make senders-check` builds and tests them, and leaves them in
`senders/build/dist/`. It needs Docker.

The settings below were run by `make characterize-tokens` on Spark 4.1.3,
Flink 2.3.1 and Airflow 3.4.1 with OpenLineage 1.55.0: each engine sent to
intake with a token, intake refused the token once it had expired, and
events arrived again after the file was replaced. The harness runs on one
host, over plain HTTP. What it did not run is marked **untested**. What an
outage of intake does was run by `make characterize-outages`, on the same
versions.

## The token

Every place that sends events needs the token mounted: the sections below
say which processes those are. In Kubernetes it is a projected volume, with
saravus's audience (**untested**, the harness replaces the file the way the
kubelet does):

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: engine
  namespace: team-sales
spec:
  serviceAccountName: engine
  containers:
    - name: engine
      image: registry.internal/engine:1.0
      volumeMounts:
        - name: saravus-token
          mountPath: /var/run/secrets/saravus
          readOnly: true
  volumes:
    - name: saravus-token
      projected:
        sources:
          - serviceAccountToken:
              path: token
              audience: saravus
              expirationSeconds: 3600
```

Mount the directory, not the file: a `subPath` mount keeps the first token
until the pod restarts. The process must be able to read the file, so set
`fsGroup` in the pod's `securityContext` if it does not run as root.

## saravus's side

Intake needs to know the cluster that signs the tokens and which team a
namespace belongs to:

```yaml
senders:
  - issuer: https://kubernetes.default.svc.cluster.local
    audience: saravus
    kind: workload
    jwksURL: https://kubernetes.default.svc.cluster.local/openid/v1/jwks
    jwksTokenFile: /var/run/secrets/kubernetes.io/serviceaccount/token
    caFile: /var/run/secrets/kubernetes.io/serviceaccount/ca.crt
ownership:
  workloads:
    - match: ^team-([a-z0-9-]+)$
      team: team-$1
```

- `issuer` is the token's `iss` claim, which depends on the cluster.
- `audience` is the one the projected volume asks for.
- `jwksTokenFile` is a token sent with the request for the keys, which the
  API server refuses to anonymous callers by default. It is not the token
  that senders present: it is for the API server, as the one Kubernetes
  mounts in intake's own pod is. By default Kubernetes binds the ClusterRole
  `system:service-account-issuer-discovery` to every ServiceAccount, which
  is enough. Bind no other role to intake's ServiceAccount: whoever obtains
  the token has its rights. The file is read before each fetch, and intake
  does not start when it is missing, empty or unreadable.
- `make chart-e2e` runs these settings in a cluster of Kubernetes 1.37.0,
  with intake installed by the Helm chart, which mounts both files.
- Checked by hand on Kubernetes 1.36.1: intake's verifier, outside the
  cluster, got 403 for the keys without the token and accepted a
  ServiceAccount's token with it. The harness reads the keys from a file,
  with `jwksFile` in place of `jwksURL`, `jwksTokenFile` and `caFile`.
- The namespace the pod runs in decides the team, not the namespace in the
  engine's settings. The first event fixes a job's team, and an event for
  that job from another team is refused.

[saravus.example.yaml](saravus.example.yaml) describes the whole file, and
[architecture.md](architecture.md) every answer intake gives.

## Spark

Put `saravus-openlineage.jar` beside OpenLineage's jar for Spark, and give
`spark-submit` both, or write the same settings into `spark-defaults.conf`:

```sh
spark-submit \
  --jars /opt/jars/openlineage-spark_2.13-1.55.0.jar,/opt/jars/saravus-openlineage.jar \
  --conf spark.extraListeners=io.openlineage.spark.agent.OpenLineageSparkListener \
  --conf spark.openlineage.namespace=team-sales \
  --conf spark.openlineage.transport.type=http \
  --conf spark.openlineage.transport.url=https://saravus-intake.internal \
  --conf spark.openlineage.transport.endpoint=/api/v1/lineage \
  --conf spark.openlineage.transport.auth.type=io.github.aimd54.saravus.openlineage.FileTokenProvider \
  --conf spark.openlineage.transport.auth.tokenFile=/var/run/secrets/saravus/token \
  job.py
```

Only the driver sends events, so only the driver needs the token. The
harness ran the driver in local mode; cluster deploy modes are
**untested**.

**Both jars must be loaded by the same class loader.** Give both with
`--jars`, or put both on the driver's class path
(`--driver-class-path`). With OpenLineage's jar on the class path and the
provider in `--jars`, the job succeeds and sends nothing. The driver's log
then says `No class matches
io.github.aimd54.saravus.openlineage.FileTokenProvider`. An image that has
OpenLineage's jar in `/opt/spark/jars` needs the provider there too.

## Flink

Put both jars in `/opt/flink/lib` of the JobManager and of the client that
submits jobs, and add to Flink's configuration in both places:

```yaml
execution.job-status-changed-listeners: io.openlineage.flink.listener.OpenLineageJobStatusChangedListenerFactory
openlineage.job.namespace: team-ingest
openlineage.flink.enableDetachedJobTracking: true
openlineage.flink.disableCheckpointTracking: true
openlineage.transport.type: http
openlineage.transport.url: https://saravus-intake.internal
openlineage.transport.endpoint: /api/v1/lineage
openlineage.transport.auth.type: io.github.aimd54.saravus.openlineage.FileTokenProvider
openlineage.transport.auth.tokenFile: /var/run/secrets/saravus/token
```

- `enableDetachedJobTracking` is required. A job submitted detached, as the
  SQL client does, otherwise sends no event when it ends, and its run stays
  open.
- `disableCheckpointTracking` stops the event the JobManager would send
  every minute while checkpoints advance. saravus does not use it.

With these settings a cancelled, a failed and a finished job each end with
one event, `ABORT`, `FAIL` and `COMPLETE`, and intake records those
outcomes. `internal/fixtures/ends/` holds the recording. OpenLineage calls
a job whose sources are all bounded a batch job, and so does saravus.

If Flink cannot find the provider's class, the SQL client refuses to submit
the job. This is the one engine that does not carry on.

### What detached tracking needs

- **The client and the JobManager both need the configuration, both jars
  and a token.** The client that submits a job sends its START, with the
  tables it reads and writes, and the JobManager sends the event that ends
  it. The TaskManagers send nothing. Application mode, where one process
  does both, is **untested**.
- **Flink's REST API must be reachable over plain HTTP**, at `rest.address`
  and `rest.port`, from both. The listener asks it when a job started, to
  give both events the same run. It builds an `http://` address whatever
  the configuration says, so it cannot ask an API that requires TLS.
- **It asks once.** If the JobManager cannot read the start time, the event
  that ends the job is not sent and is not tried again; if the client
  cannot, START is not sent.

The last two come from the source of OpenLineage 1.55.0; the harness did
not make the API fail. saravus does not guess an outcome: a run whose end
was lost stays open.

## Airflow

Airflow needs `apache-airflow-providers-openlineage` (2.21.2 was run) and
`saravus_openlineage.py` where Python finds it. Either of these works:

- a directory on `PYTHONPATH`;
- the plugins folder, `/opt/airflow/plugins` unless
  `AIRFLOW__CORE__PLUGINS_FOLDER` says otherwise.

```sh
AIRFLOW__OPENLINEAGE__NAMESPACE=team-sales
AIRFLOW__OPENLINEAGE__TRANSPORT='{"type": "http", "url": "https://saravus-intake.internal", "endpoint": "/api/v1/lineage", "auth": {"type": "saravus_openlineage.FileTokenProvider", "tokenFile": "/var/run/secrets/saravus/token"}}'
```

**Give each Airflow instance a namespace of its own.** The provider works
a run's ID out from this setting, the DAG, the logical date and how often the
DAG run was cleared, and for a task also from its name, its try and its map
index. Two instances that share the namespace, and have a DAG of one name on
one schedule, send the same jobs with the same run IDs. saravus then shows two
runs as one, and a failure in either instance counts for both. Names such as
`team-sales-reports` and `team-sales-exports` keep them apart. Changing the
namespace makes new jobs; the old ones keep their history and get no new run.

The scheduler sends the events of DAG runs, and the process that runs a
task sends the task's. Both need the module, the settings and the token.
The harness ran `airflow standalone`; workers in pods of their own are
**untested**.

**When Airflow cannot import the module, DAGs succeed and send nothing.**
The scheduler's log and the task's then say `No module named
'saravus_openlineage'`.

### Spark jobs started from Airflow

With `AIRFLOW__OPENLINEAGE__SPARK_INJECT_PARENT_JOB_INFO=True`, a job
submitted by `SparkSubmitOperator` names the task that started it.

`AIRFLOW__OPENLINEAGE__SPARK_INJECT_TRANSPORT_INFO=True` is not enough to
send its events: Airflow passes on the address and a static API key, but no
other kind of authentication. The Spark job then succeeds while intake
answers 401 to each of its events. Give the job the settings of the Spark
section, in the operator's `conf` or in `spark-defaults.conf`, with both
jars and a token where its driver runs:

```python
SparkSubmitOperator(
    task_id="compute_revenue",
    application="/opt/jobs/revenue.py",
    conf={
        "spark.jars": "/opt/jars/openlineage-spark_2.13-1.55.0.jar,/opt/jars/saravus-openlineage.jar",
        "spark.extraListeners": "io.openlineage.spark.agent.OpenLineageSparkListener",
        "spark.openlineage.namespace": "team-sales",
        "spark.openlineage.transport.type": "http",
        "spark.openlineage.transport.url": "https://saravus-intake.internal",
        "spark.openlineage.transport.auth.type": "io.github.aimd54.saravus.openlineage.FileTokenProvider",
        "spark.openlineage.transport.auth.tokenFile": "/var/run/secrets/saravus/token",
    },
)
```

Airflow adds no transport setting to a job whose `conf` already has one,
so the two do not mix. Transport settings kept only in
`spark-defaults.conf`, with the injection on, are **untested**: turn the
injection off there.

## Sending to another tool as well

OpenLineage's clients have a `composite` transport, which sends each event to
several places. With it, an engine can send to saravus and to another tool that
reads OpenLineage events. Each destination has a name, here `saravus` and
`other`, and settings of its own, so saravus's token goes to saravus only.

`make characterize-both` ran the settings below on the versions named above.
Each engine sent a run to `saravus intake` and to Marquez 0.51.1, which received
the same events. With either one stopped, the other received all of them.

**Spark**: replace the `spark.openlineage.transport` settings with these.

```sh
  --conf spark.openlineage.transport.type=composite \
  --conf spark.openlineage.transport.transports.saravus.type=http \
  --conf spark.openlineage.transport.transports.saravus.url=https://saravus-intake.internal \
  --conf spark.openlineage.transport.transports.saravus.endpoint=/api/v1/lineage \
  --conf spark.openlineage.transport.transports.saravus.auth.type=io.github.aimd54.saravus.openlineage.FileTokenProvider \
  --conf spark.openlineage.transport.transports.saravus.auth.tokenFile=/var/run/secrets/saravus/token \
  --conf spark.openlineage.transport.transports.other.type=http \
  --conf spark.openlineage.transport.transports.other.url=https://marquez.internal \
  --conf spark.openlineage.transport.transports.other.endpoint=/api/v1/lineage \
```

**Flink**: replace the `openlineage.transport` settings, for the client and the
JobManager.

```yaml
openlineage.transport.type: composite
openlineage.transport.transports.saravus.type: http
openlineage.transport.transports.saravus.url: https://saravus-intake.internal
openlineage.transport.transports.saravus.endpoint: /api/v1/lineage
openlineage.transport.transports.saravus.auth.type: io.github.aimd54.saravus.openlineage.FileTokenProvider
openlineage.transport.transports.saravus.auth.tokenFile: /var/run/secrets/saravus/token
openlineage.transport.transports.other.type: http
openlineage.transport.transports.other.url: https://marquez.internal
openlineage.transport.transports.other.endpoint: /api/v1/lineage
```

**Airflow**: set the retries and the time limits too. Without them, a failure
of the first destination loses events for the second.

```sh
AIRFLOW__OPENLINEAGE__TRANSPORT='{"type": "composite", "transports": {"saravus": {"type": "http", "url": "https://saravus-intake.internal", "endpoint": "/api/v1/lineage", "auth": {"type": "saravus_openlineage.FileTokenProvider", "tokenFile": "/var/run/secrets/saravus/token"}, "retry": {"backoff_factor": 1, "read": 1}}, "other": {"type": "http", "url": "https://marquez.internal", "endpoint": "/api/v1/lineage", "retry": {"backoff_factor": 1, "read": 1}}}}'
AIRFLOW__OPENLINEAGE__EXECUTION_TIMEOUT=40
AIRFLOW__CORE__TASK_SUCCESS_OVERTIME=60
```

Leave `continueOnFailure` and `withThreadPool` (Spark and Flink) and
`continue_on_failure` and `continue_on_success` (Airflow) at their defaults,
which are true. Without them, one destination's answer can keep an event from
the other.

### When one of the two fails

The destination that fails loses what
[a single one would](#when-intake-is-unavailable). What the other receives, when
the first fails for 18 seconds:

| Sender | The other destination receives |
|---|---|
| Spark, Flink | every event |
| Airflow, the settings above | every event |
| Airflow, default settings | every event of DAG runs; no task event when the destination listed first answers 503 or never answers |

Spark and Flink send to both at once. Airflow sends to one after the other, in
the order of the settings, and tries the first again before it turns to the
second. By default Airflow stops a task's sending after 10 seconds, when the
first destination may still be retried. `"read": 1` limits the attempts at a
server that accepts a connection and does not answer: two, of 5 seconds each.

Either destination can hold the engine, whichever of the two it is:

| One destination | Spark, per event, outside its actions | Flink, submitting and cancelling | Airflow, before and after a task, default | Airflow, the settings above |
|---|---|---|---|---|
| answers 503 | up to 5 seconds | 4 seconds longer each | 13 seconds each | 20 seconds each |
| refuses connections | nothing | nothing | 9 seconds each | 30 seconds each |
| never answers | 5 seconds | 4 seconds longer each | 13 seconds each | 10 seconds each |
| answers after 3 seconds | 3 seconds | 2 seconds longer each | 3 seconds each | 3 seconds each |

A Spark application waits at its end for the events still queued: with a
destination that never answered, it ended about 20 seconds after its last
action. In Airflow the times of two failing destinations add up, until the limit
(**untested**).

A destination that never answers may have stored the event all the same. Airflow
sends it again, so the other tool may receive it more than once. intake stores
it once.

### Spark jobs that Airflow starts

With `AIRFLOW__OPENLINEAGE__SPARK_INJECT_TRANSPORT_INFO=True`, Airflow passes
both destinations on to the Spark job, without saravus's token. The other tool
receives the job's events, and intake answers 401 to each. Give the job both
destinations in its `conf`, as for [one](#spark-jobs-started-from-airflow).

## When a token is missing or refused

No engine stops or slows its work for an event lost this way, and none
sends it again:

| The file | What the provider does | What is lost |
|---|---|---|
| is missing, empty, or holds more than a token | raises an error, so nothing is sent | every event until the file is back |
| holds an expired token | sends it; intake answers 401 | every event until the token is renewed |

The next event reads the file again, so events resume without a restart.
Those sent in between are gone, which shows in saravus as follows:

- a run whose START was stored and whose end was refused stays open;
- a Flink job whose START was refused appears once it ends, without the
  tables it read and wrote.

Where each engine says so:

| Engine | Log | Missing or empty file | Refused token |
|---|---|---|---|
| Spark | the driver's | `the token file ... is empty`, `reading the token file ...` | `code: 401` |
| Flink | the JobManager's, and the client's for START | the same | the same |
| Airflow | the task's, and the scheduler's for DAG runs | `the token file ... is empty`, `No such file or directory` | `401 Client Error` |

Intake logs `token refused` with the reason.

To check a new sender, run one job and look for its events in saravus: an
engine that reports success says nothing about whether they arrived.

## When intake is unavailable

**An outage of intake longer than a few seconds loses events.** No client
keeps an event to send it later: it retries for a while at most, then
logs an error, drops the event and goes on. The engine's work succeeds either way.
Intake answers 503 while it starts, when it cannot reach its store or an
issuer's keys, and when the store is too busy or too full to save an event. It
answers 429 when a sender is above its rate. Both come with `Retry-After`;
5 seconds is what it sends with 503, and what was run here for both.

| Sender | On 503 and 429 | On a refused connection |
|---|---|---|
| Spark, Flink | one more attempt, after `Retry-After` | none: the event is lost at once |
| Airflow, a DAG run's events | five more, each after `Retry-After`: about 25 seconds | five more, over about 9 seconds |
| Airflow, a task's events | the same, stopped after 10 seconds: two more | five more, over about 9 seconds |

No event arrived twice in these runs. A client that sends again after a
lost answer can cause it, and intake stores such an event once.

### What the retry costs Spark and Flink

The OpenLineage client has no setting for its retries. An event is lost
when intake still answers 503 or 429 at the second attempt, or when nothing
listens on its address, however briefly. What the one retry costs:

- **Spark** sends from a thread of its own, one event after the other, so
  actions take no longer. The application waits at its end for the events
  still queued, up to 5 seconds each: with an intake that failed for 18
  seconds, one that stopped right after a write ended about 20 seconds later.
- **Flink**'s client sends START before the submission returns, which then
  takes about 5 seconds longer. The JobManager sends the last event before
  the job is shown as cancelled, which took about 4 seconds longer.

### Longer retries in Airflow

These settings are recommended. They let a task's events outlast an outage
of about 25 seconds, such as a restart of intake:

```sh
AIRFLOW__OPENLINEAGE__TRANSPORT='{"type": "http", "url": "https://saravus-intake.internal", "endpoint": "/api/v1/lineage", "auth": {"type": "saravus_openlineage.FileTokenProvider", "tokenFile": "/var/run/secrets/saravus/token"}, "retry": {"backoff_factor": 1}}'
AIRFLOW__OPENLINEAGE__EXECUTION_TIMEOUT=40
AIRFLOW__CORE__TASK_SUCCESS_OVERTIME=60
```

- `backoff_factor` spreads the attempts at a refused connection over 30
  seconds instead of 9. The other retry settings keep their defaults.
- `EXECUTION_TIMEOUT` is how long Airflow lets a task's event take, 10
  seconds by default, which cuts the retries short.
- `TASK_SUCCESS_OVERTIME` is how long a task's process may go on after its
  work succeeded, 20 seconds by default. It has to exceed
  `EXECUTION_TIMEOUT`.

They cost nothing while intake answers. While it does not, a task holds its
worker slot longer, once before its work and once after:

| Intake fails for 18 seconds | Default, before and after | Recommended, before and after |
|---|---|---|
| 503 or 429 | 13 seconds each, both events lost | 20 seconds each, both events arrive |
| refused connections | 9 seconds each, both events lost | 30 seconds each, both events arrive |

A longer outage still loses a task's events, after about 25 seconds of 503
or 30 seconds of refused connections on each side. A server that accepts
connections and never answers holds a task until the limit is reached, and
for 3 seconds more.

The end of a DAG run does not wait for its last task's event: every run
was marked successful within 5 seconds of the task's work.
