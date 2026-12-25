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

Logs go to standard error, one JSON object per line but for the lines that
name the addresses at start and a fatal error. With a login, `web`'s lines
with `"msg":"view"` say who looked at what, so they name people: keep them as
long as your rules for such data allow, and no longer.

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

## Going back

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
pg_dump --format=custom --file=saravus.dump "$DATABASE_URL"
```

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

Check it rather than trust it: compare `SELECT count(*), max(received_at) FROM
events` with the time of the backup, open a journey you know, and see that a
new event is stored. Try a restore before you need one.

**What was recorded after the backup is lost**, and senders do not send it
again. If you keep the engines' logs with OpenLineage's console transport,
`saravus replay` sends the events in them; an event that is already recorded
changes nothing.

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
- Raw events are kept for 14 days, and an hourly task in `intake` removes older
  ones.
