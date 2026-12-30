# Operating saravus

For an installation made with the Helm chart ([install.md](install.md)), in
the namespace `saravus` under the release's name `saravus`.

## What to watch

[metrics.md](metrics.md) lists the measures and what to do about each alert.
Turn on `metrics.enabled` and let Prometheus' namespace in. With the
Prometheus operator, `prometheusRule.enabled` installs the alerts, and a
PodMonitor finds the pods:

```yaml
apiVersion: monitoring.coreos.com/v1
kind: PodMonitor
metadata:
  name: saravus
  namespace: saravus
spec:
  selector:
    matchLabels:
      app.kubernetes.io/name: saravus
  podMetricsEndpoints:
    - port: metrics
```

**A ready pod may be unable to reach Postgres.** Ready means that the role
has started ([ADR-0026](adr/0026-upgrades-one-release-at-a-time.md)): during
an outage `intake` goes on answering 503 with `Retry-After`, which has senders
try again, and `web` shows what it last read. The alert SaravusStoreUnreachable
tells of it.

**A ready `intake` may lack an issuer's keys.** It waits for them for 30
seconds at most ([ADR-0040](adr/0040-keys-before-the-first-event.md)). Then it
logs `ready without the keys of every issuer` with their names, answers 503 to
those issuers' senders, and goes on trying.

Logs go to standard error, one JSON object per line but for the lines that
name the addresses at start and a fatal error. With a login, `web`'s lines
with `"msg":"view"` say who looked at what, so they name people: keep them as
long as your rules for such data allow, and no longer.

## Behind a proxy or a gateway

**Do not let it compress anything under `/api/`.** These answers can hold
text that one team's senders chose beside text that team may not read.
Compressed together, their size can tell whoever watches the network about
the second ([ADR-0037](adr/0037-journeys-are-not-compressed.md)). `web` sends
them uncompressed and with `Cache-Control: no-transform`, which asks proxies to
leave them so. Not every proxy heeds it, so set it there too.

**Do not let it cut long answers.** An open journey is one request to
`/api/v1/journeys/<id>/live` that lasts as long as the page, with something
sent at least every 10 seconds. A gateway that limits how long a request may
take cuts it each time, and the page says "Connection lost" for a few seconds:
Envoy Gateway's limit is 15 seconds unless a route says otherwise. The chart's
HTTPRoute to `web` turns the limit off with `timeouts.request: 0s`, which the
Gateway API leaves to each gateway to support. Elsewhere, turn it off for that
path.

The interface's own files, under `/assets/`, are the same for everybody and
hold nothing recorded, so they are safe to compress. They are nearly all of
what a first visit loads beside the journeys. Where compression is set by
path, turn it on for `/assets/` alone.

To check, ask through the proxy as a browser would, with the cookie of a
session of yours in `COOKIE` as `name=value`. The answer must be a 200 without
a `content-encoding` header:

```sh
curl --silent --show-error --cookie "$COOKIE" --output /dev/null --dump-header - \
  --header 'Accept-Encoding: gzip, br, zstd' https://saravus.internal/api/v1/journeys
```

A refusal says nothing about the others: a proxy may leave it alone because
it is short.

## Changing the configuration

Change the file and run the same `helm upgrade`. The pods restart, one new
pod before an old one stops, and events go on being recorded. `web` keeps its
sessions in memory, so each person logs in again, which shows no page while
the provider's own session lasts.

A configuration that cannot be read stops the new pod, and the old ones go on
serving. `kubectl logs` lists every error in it.

The database URL is read at start. After changing its Secret, restart both:

```sh
kubectl --namespace saravus rollout restart deployment/saravus-intake deployment/saravus-web
```

## Upgrading

Go one minor version at a time, and read the release's notes first. A minor
version may bring migrations, and a patch version has none. The new pods
migrate the database while the old ones serve.

1. Make a backup.
2. Run `helm upgrade` with the new version and `--wait`.
3. Check that events arrive: `saravus_intake_events_total{outcome="stored"}`
   grows.

A pod that migrates, or waits for one that does, is not ready, for as long as
an index takes to build on a large table. A Deployment reports that it is not
progressing after 10 minutes, and `helm --wait` gives up at its `--timeout`;
neither stops the migration.

A migration also waits while another session holds the table it changes, such
as a backup that is still running. It tries again every few seconds, so that
events go on, and the log of the new pod names it. Let the backup finish.

**From a version without `retention`:** it kept runs for a year. The first
`intake` that starts with the new one removes runs older than 90 days, but for
the last 84 of each job. Set `runsDays: 365` in the same upgrade to keep them.

## Going back

A version refuses a configuration with a section or a key it does not know,
such as `retention` or `sourceURL` before the version that brought it. `helm rollback` brings back the
configuration of the release it returns to. With `helm upgrade` to an older
version, remove it first.

The version before runs on the schema of the next minor one, so `helm
rollback saravus` is enough after an upgrade by one minor version. If a
migration does not allow it, the old binary stops at start and names it. Go
forward to a fixed version then, or restore the backup.

## Backup and restore

Postgres holds everything. The configuration and the values belong in version
control, and the Secrets where you keep secrets.

Back the database up with what you use for others. `pg_dump` is enough for a
small one:

```sh
pg_dump --format=custom --file=saravus.dump --exclude-table-data-and-children=raw_events "$DATABASE_URL"
```

This needs `pg_dump` 16 or later, and leaves the raw events out, which are
most of the size: nothing that `saravus` shows is read from them. Without the
option they are in the dump. An event sent again after a restore is recorded
again and changes nothing.

To restore, nothing may write meanwhile:

```sh
kubectl --namespace saravus scale deployment/saravus-intake deployment/saravus-web --replicas=0
pg_restore --no-owner --exit-on-error --dbname="$EMPTY_DATABASE_URL" saravus.dump
```

Then point the Secret at the restored database and start the replicas again,
as many as before:

```sh
kubectl --namespace saravus scale deployment/saravus-intake --replicas=2
kubectl --namespace saravus scale deployment/saravus-web --replicas=1
```

Check it rather than trust it: compare `SELECT count(*), max(started_at) FROM
runs` with the time of the backup, open a journey you know, and see that a
new event is stored. Try a restore before you need one.

**What was recorded after the backup is lost**, and senders do not send it
again. If you keep the engines' logs with OpenLineage's console transport,
`saravus replay` sends the events in them; an event that is already recorded
changes nothing.

## How long things are kept

The `retention` section of the configuration sets three limits, in whole days,
and [saravus.example.yaml](saravus.example.yaml) says what each is for:

| Setting | Default | From | What goes |
|---|---:|---:|---|
| `rawEventsDays` | 14 | 0 | the events as they came, by whole days in UTC; with 0 none is kept |
| `runsDays` | 90 | 7 | runs, but not the last 84 of each job, nor one that another run names as its parent |
| `hopsDays` | 400 | 35 | jobs, datasets and edges that no event has named since, but not a stream that has not ended |

`intake` removes what is past them at start and once an hour. Before it does,
it logs the three dates that this comes to: look for `about to remove` in its
log.

Journeys do not depend on raw events, and most of the disk goes to them: lower
`rawEventsDays` first where the database is too large.

Raw events are in the table `raw_events`, in a part for each day such as
`raw_events_20261226`, which is dropped whole. `intake` makes the parts for the
next 7 days. An archive can copy the part of a day with `COPY` before it goes.

A long transaction on `raw_events`, such as a dump of it, keeps a part from
being dropped. `intake` waits for a second, during which events wait too, logs
`pruning failed`, and tries again an hour later.

**A shorter limit cannot be undone.** What it removes is only in a backup, so
make one first. A large backlog goes in small steps, which can take hours, and
events are recorded meanwhile.

Postgres uses the space of deleted rows again, and does not give it back to the
disk. After a much shorter limit, `VACUUM FULL runs` does, and `intake` stops
recording events for as long as it works.

**A longer limit** keeps what is there from now on. Nothing that has gone
returns.

## When a node is lost or drained

`intake` has two replicas on two nodes where it can, and a disruption budget
that lets one go at a time. `web` has one: when its node is lost, nobody can
open the interface until Kubernetes starts another pod and it has read the
store. Events are recorded meanwhile.

## Growing

- `intake`: raise `intake.replicas`. Each sender's rate is counted in each
  replica, so more of them let a sender send more.
- `web`: raise `web.resources`. Its memory grows with the number of hops,
  which [ADR-0022](adr/0022-the-graph-in-memory.md) measures. A second replica
  is not possible, since sessions are in memory.
- The database: [the limits](#how-long-things-are-kept) set how large it grows.
