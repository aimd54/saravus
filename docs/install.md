# Installing saravus in Kubernetes

The Helm chart in `charts/saravus` installs `saravus intake`, which receives
events, and `saravus web`, which serves the interface.
[ADR-0032](adr/0032-a-helm-chart-that-opens-nothing.md) gives its reasons,
and [values.yaml](../charts/saravus/values.yaml) every value.

Each [release](https://github.com/aimd54/saravus/releases) has the chart at
`oci://ghcr.io/aimd54/charts/saravus` and the image at
`ghcr.io/aimd54/saravus`, both under its version without the `v`. The chart
names the image of its own version. [SECURITY.md](../SECURITY.md) says how to
check a release before installing it.

Once the steps below have made the namespace, the Secrets and the two files:

```sh
helm upgrade --install saravus oci://ghcr.io/aimd54/charts/saravus \
  --version 0.3.0 --namespace saravus \
  -f values.yaml --set-file config=saravus.yaml
```

To install what a checkout holds, push its image to a registry of your own:

```sh
make image IMAGE=registry.internal/saravus:dev
docker push registry.internal/saravus:dev
helm upgrade --install saravus charts/saravus --namespace saravus \
  --set image.repository=registry.internal/saravus --set image.tag=dev \
  -f values.yaml --set-file config=saravus.yaml
```

## What the cluster needs

- Kubernetes 1.30 or later.
- Postgres 16 or later, and a database for saravus. Its role creates and
  changes tables, since both roles bring the schema up to date.
- A network plugin that enforces network policies. Without one the policies
  are accepted and do nothing.
- For HTTPRoutes, a gateway of the Gateway API that ends TLS.
- For the alert rules, the Prometheus operator.

## 1. The namespace and the database's Secret

```sh
kubectl create namespace saravus
kubectl label namespace saravus pod-security.kubernetes.io/enforce=restricted
```

The database's URL has this form:

```text
postgres://saravus:<password>@postgres.internal:5432/saravus?sslmode=verify-full
```

Put it into the Secret through a file, so that it is in no command and no
history. The first line waits for the URL to be pasted:

```sh
read -r url
(umask 077; printf %s "$url" > database-url)
kubectl create secret generic saravus-database --namespace saravus --from-file=url=database-url
unset url
```

Delete `database-url` afterwards. It must not end with a newline, which is why
`printf` writes it: a Secret keeps one, and saravus then says that `sslmode is
invalid`.

`verify-full` checks the server's certificate and name. For a private
authority, put its certificate in a ConfigMap and name it in
`trustedCA.existingConfigMap`; it is then trusted beside the public ones, for
the identity provider, the metrics API and the catalog too.

## 2. The configuration

`saravus.yaml` is one file for both roles.
[saravus.example.yaml](saravus.example.yaml) describes it, and
[senders.md](senders.md) the part about senders. It goes into a ConfigMap, so
it must hold no secret. The chart refuses some common mistakes, such as a
password in a URL or a setting called `clientSecret`. That check finds no
secret in another form, so it is no guarantee: read the file before you install
it. The chart mounts the files it names:

| Setting | File | Mounted by |
|---|---|---|
| `senders[].jwksTokenFile` | `/var/run/secrets/kubernetes.io/serviceaccount/token` | always, in `intake` |
| `senders[].caFile` | `/var/run/secrets/kubernetes.io/serviceaccount/ca.crt` | always, in `intake` |
| `login.assertionFile`, `metrics.tokenFile`, `catalog.tokenFile` | `/var/run/secrets/saravus/<file>` | an entry of `web.tokens` |
| `login.clientSecretFile` | `/var/run/secrets/saravus/client-secret` | `web.clientSecret` |

Its `retention` section says how long events, runs and jobs are kept;
[operate.md](operate.md#how-long-things-are-kept) has the defaults.

The tokens are those of the ServiceAccount `saravus-web`, for the audience
that the entry names. A provider that accepts them as a client's assertion has
to trust the cluster's issuer and the subject
`system:serviceaccount:saravus:saravus-web`.

## 3. The values

```yaml
database:
  existingSecret: saravus-database
intake:
  route:
    enabled: true
    parentRefs: [{name: public, namespace: gateway, sectionName: https}]
    hostnames: [saravus-intake.internal]
web:
  tokens:
    - file: idp-token
      audience: https://sso.internal/realms/platform
  route:
    enabled: true
    parentRefs: [{name: public, namespace: gateway, sectionName: https}]
    hostnames: [saravus.internal]
networkPolicy:
  intake: {from: [gateway, team-sales]}
  web: {from: [gateway]}
  metrics: {from: [monitoring]}
metrics:
  enabled: true
```

- **`networkPolicy` lets no namespace in until it is listed.** That holds only
  if the cluster's network plugin enforces policies, and pods on their node's
  own network may connect all the same. If a gateway runs there and is refused,
  add a policy of your own for it. Policies add up.
- **`sectionName` names the gateway's listener that ends TLS.** A route that
  names none joins every listener that takes it, one for plain HTTP included,
  and tokens and sessions would then travel in clear. The chart refuses a
  `parentRef` with neither `sectionName` nor `port`; it cannot see whether the
  one named uses TLS.
- What the pods may reach is not restricted. `networkPolicy.intake.egress`
  and `networkPolicy.web.egress` take rules in the form of a NetworkPolicy;
  once there is one, everything else is refused, name lookups included. Both
  roles need DNS and Postgres. `intake` needs the issuers of its senders,
  and `web` the provider, the metrics API and the catalog.
- **A route to `web` is refused while the configuration has no `login`**,
  since `web` would show every team's names to whoever reaches the gateway.
  Its host is that of `login.publicURL`.
- Requests cross the cluster's network in clear between the gateway and the
  pods, with the senders' tokens in them. Use a network that encrypts traffic
  between nodes if others can read it.
- **The gateway must not compress `web`'s answers under `/api/`**, nor cut one
  that lasts ([operate.md](operate.md#behind-a-proxy-or-a-gateway)).
- `intake`'s route carries only `POST /api/v1/lineage`. Engines in the same
  cluster can use the Service, `http://saravus-intake.saravus.svc`.

## 4. Checking the installation

```sh
kubectl --namespace saravus rollout status deployment/saravus-intake
kubectl --namespace saravus rollout status deployment/saravus-web
```

A pod is ready once the database's schema is up to date. `intake` also waits
for the keys of its senders' issuers, for 30 seconds at most, and `web` until
it has read the store. One that stays unready says why in its log. An `intake`
that is ready may lack the keys of an issuer: [operate.md](operate.md) says
how to tell.

Ready pods do not show that events arrive. Set up one sender
([senders.md](senders.md)), run one job, and look for its table in the
interface. Without a route, `kubectl --namespace saravus port-forward
service/saravus-web 8080:80` serves it on <http://127.0.0.1:8080>, which a
login does not allow: the provider sends browsers back to `login.publicURL`.

## The relay

`saravus relay` runs in Trino's pod, which this chart does not install.
[trino.md](trino.md) gives the container to add there.

## Without Kubernetes

The binary is the same. Run `saravus intake` and `saravus web` behind a proxy
that ends TLS, with `SARAVUS_DATABASE_URL` in their environment. The proxy
must not compress `web`'s answers under `/api/`
([operate.md](operate.md#behind-a-proxy-or-a-gateway)).
[architecture.md](architecture.md) lists their flags.

Where `intake` runs, set `options timeout:2` in `/etc/resolv.conf`, as the
chart does for its pods. A lost DNS query is then sent again after 2 seconds.
The default is 5, which is all the time that a fetch of an issuer's keys has.
