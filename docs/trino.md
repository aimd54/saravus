# Lineage from Trino and Superset

`saravus relay` runs beside Trino's coordinator, takes finished queries
from Trino's HTTP event listener and sends them to intake. This guide says
how to set up Trino, the relay, intake and Superset.
[docs/architecture.md](architecture.md), under "The Trino relay",
describes what is recorded and how.

`make characterize-relay` runs these settings against the Trino in
`hack/characterize/pins.env` (484). The ones marked *untested* are
written from documentation and have not been run.

## Before anything: Trino authenticates its users

**Do not run the relay beside a Trino without authentication.** A job is
named after Trino's user and belongs to that user's team. Without
authentication a client names any user it likes, and writes lineage as
that person.

- Set `http-server.authentication.type`. The guide was run with
  `PASSWORD`; other types are *untested*.
- Leave `http-server.authentication.allow-insecure-over-http` at `false`,
  its default.
- Refuse impersonation, except to services that need it, such as
  Superset. Whoever may impersonate a person writes to that person's jobs,
  and two setups let every user do it: `access-control.name=allow-all`,
  and file rules (`access-control.name=file`) that have `principals` rules
  and no `impersonation` rules. With file rules, write the
  `impersonation` section, and check that a person cannot use another's
  name: `trino --user alice --session-user bruno --execute 'SELECT 1'`
  must fail with `Access Denied`.
- Give Trino its users' groups, through a group provider, if teams are to
  come from them. The guide was run with a file.

## Trino's listener

In `etc/event-listener.properties`, or a file named in
`event-listener.config-files` (*untested*) if another listener is used
already:

    event-listener.name=http
    http-event-listener.log-created=false
    http-event-listener.log-completed=true
    http-event-listener.connect-ingest-uri=http://127.0.0.1:8082/trino
    http-event-listener.connect-retry-count=10
    http-event-listener.connect-retry-delay=1s
    http-event-listener.connect-backoff-base=2
    http-event-listener.connect-max-delay=1m

Retries are off by default, and an event sent while the relay restarts is
then lost. With these, Trino keeps trying for some minutes, and the relay
records a query it is sent twice once. Set the listener on the
coordinator, which alone sends events.

## The relay

It listens on loopback only, and believes what it is sent there. In
Kubernetes it is a second container in the coordinator's pod; on a
machine that people log in to, any of them could post to it, so it does
not belong there. For the same reason the pod must not set
`hostNetwork: true`: the relay would then listen on the node's loopback
address, which every process and every other such pod on the node can
reach.

It answers only requests whose `Host` is `localhost` or a loopback
address, so give the listener one of those and no other name.

Its file needs these two sections;
[docs/saravus.example.yaml](saravus.example.yaml) documents every key:

    relay:
      target: https://saravus-intake.internal
      caFile: /etc/saravus/ca.crt
      tokenFile: /var/run/secrets/saravus/intake-token
      jobNamespace: trino
      datasetNamespace: trino://trino.internal:8080
      users:
        etl: team-a
    ownership:
      people:
        - match: ^/?team-([a-z0-9-]+)$
          team: team-$1

- `target` uses https, except on loopback. The guide was run on loopback;
  a `caFile` against a real certificate is *untested*.
- `datasetNamespace` is matched by the aliases for Trino's tables. If
  Trino's own OpenLineage listener was used before, or Airflow reports
  Trino's tables, give the name they use, `trino://host:port`.
- `users` gives a team to users whose groups name none or several, such
  as service accounts.
- `ownership.people` is the same as in intake's file.

The pod of the coordinator, in part (*untested* as a manifest; the
harness runs the same two processes in one network namespace):

    spec:
      serviceAccountName: saravus-relay
      terminationGracePeriodSeconds: 60
      containers:
        - name: coordinator
          # ...
        - name: relay
          args: [relay, --config, /etc/saravus/relay.yaml]
          volumeMounts:
            - {name: relay-config, mountPath: /etc/saravus, readOnly: true}
            - {name: intake-token, mountPath: /var/run/secrets/saravus, readOnly: true}
      volumes:
        - name: relay-config
          configMap: {name: saravus-relay}
        - name: intake-token
          projected:
            sources:
              - serviceAccountToken:
                  path: intake-token
                  audience: saravus
                  expirationSeconds: 3600

The kubelet renews the projected token, and the relay reads it again for
every event. Mount it in the relay's container only. The pod has one
ServiceAccount, so Trino's container runs as the listed one: leave Trino
without the token's volume, and with `automountServiceAccountToken: false`
unless Trino itself calls the API server.

The kubelet cannot probe a loopback address, so leave the relay without
an HTTP probe; it restarts when it exits. `GET /status` on the same
address gives its counts, which are logged too.

Prometheus cannot reach a loopback address either. With `--metrics-addr
0.0.0.0:9092` the relay serves its counts, and nothing else, on a port of
its own; [docs/metrics.md](metrics.md) says what they are and how to keep
others from it.

## Intake

List the relay in intake's file:

    senders:
      - issuer: https://kubernetes.default.svc.cluster.local
        audience: saravus
        kind: workload
        actsFor:
          - namespace: trino
            name: saravus-relay
            jobNamespaces: [trino, dashboards]
            rate:
              perSecond: 200
              burst: 1000

- `namespace` and `name` are the coordinator pod's ServiceAccount. No
  `ownership.workloads` pattern may match that namespace; intake refuses
  to start otherwise.
- `jobNamespaces` holds the relay's `jobNamespace`, and the dashboards'.
  Nobody else may write to them.
- Each query recorded is two events, so `perSecond` is twice the writes
  and dashboard loads to expect. Above it the relay waits, and its queue
  fills.
- Add the aliases for Trino's tables, as in the example.

Roll out intake with this configuration before the relay.

## Airflow

A write sent by an Airflow task is named after its user, DAG and task,
read from the client info that Airflow's Trino hook sends. If Airflow's
own OpenLineage integration is on, it reports the same write under
Airflow's job name, and the table shows two jobs writing it. Choose one:

- `skipAirflow: true` under `relay` leaves such writes to Airflow. A user
  who copies that client info then hides their own writes.
- Otherwise turn Airflow's integration off for those operators
  (*untested*).

## Superset

A dashboard is recorded as a job that reads the tables behind its charts,
from queries tagged with the dashboard's ID. Superset adds the tag through
[senders/superset/dashboard_tags.py](../senders/superset/dashboard_tags.py).
Put the file beside `superset_config.py` in every Superset process, the
Celery workers included, and add to `superset_config.py`:

    from dashboard_tags import tag_dashboard as DB_CONNECTION_MUTATOR

If there is a `DB_CONNECTION_MUTATOR` already, call `tag_dashboard` with
the same arguments at its end and return what it returns. An error inside
`tag_dashboard` leaves the query without its tag and does not fail it; an
error in another mutator still fails the person's chart. It was run with
Superset 6.1.0, in the web process and in a Celery worker.

Then say who Superset is, in the relay's file, under `relay`:

    dashboards:
      jobNamespace: dashboards
      principals: [superset]
      list:
        - id: 12
          team: team-a
          name: Revenue

- `principals` holds who Superset authenticates to Trino as, the user of
  its connection. When Superset impersonates the people who use it, that
  is Superset still, and with certificates or Kerberos it is the whole
  principal (both *untested*). Anyone else can send the tag too, and
  theirs is ignored.
- `list` gives a dashboard its team and the name shown, `Revenue (12)`.
  A dashboard that is not listed is `unowned` and shown as `12`. List it
  with its name from the start: another name is another job.
- At most `maxOthers` dashboards that are not listed are recorded, 1000
  by default, counted from the relay's start. Anyone who can use Superset
  can fill those places with made-up IDs, so list every dashboard that
  matters: a listed one needs no place.

The tag comes from the browser. A person who can use Superset can send
another dashboard's ID, or one that does not exist, so a dashboard's hop
says what was tagged with it, and proves nothing about its team.

Untagged reads are not recorded: SQL Lab, a chart opened outside a
dashboard, and any other client.

## Known limits

- A query appears once it has finished. Events are lost when the relay's
  queue is full, when it stops before intake answers, and when it is down
  for longer than Trino retries.
- A failed insert stops marking its table at risk once the same user, or
  the same task, writes the table again. A success by another user is
  another job.
- A task that writes several tables is one job, judged by its last query.
- Intake cannot record a table whose name has a NUL character or is over
  1300 bytes with the namespace. A write to such a table is not recorded,
  and is counted as `unstorable`. A write that only reads one is recorded
  without it, so the journey lacks that input; the relay logs the query's
  ID and counts what it left out as `unstorableInputs`.
- A query that fails before it names a table, run by a service as another
  user, is not recorded: it looks like a refused impersonation.
- A failed write on a missing table or column names no table, so without
  an Airflow task it is logged and not recorded.
- An `INSERT` or a tagged read of more tables than fit in
  `intake.maxEventBytes` is refused by intake.
- A dataset's name joins the catalog, the schema and the table with dots,
  as Trino's OpenLineage listener does. Two tables whose own names hold
  dots can share one.
- A table whose name holds `$` is taken for one of Trino's hidden tables
  and left out of what a query reads.
- `MERGE` and `UPDATE` count rows as Trino does: each changed row as one
  removed and one added.
- A materialized view's refresh is recorded as a write of what Trino
  names as its output (*untested*).
- A job keeps its first team. When a user or a dashboard moves to another,
  intake refuses the events that name the new one, and the relay logs it.
- A dashboard's repeated successful reads of a table are sent at most
  every five minutes; every failure is sent, and the successes until one
  that began after it.
- A dashboard is judged by the query that began last, so a load where one
  chart fails and a later one succeeds is shown as viewed.
- A dashboard's query that Superset cancels is not recorded.
