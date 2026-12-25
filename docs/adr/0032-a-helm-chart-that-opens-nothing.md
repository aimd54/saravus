# ADR-0032: A Helm chart that opens nothing by itself

- Status: accepted
- Date: 2026-12-25
- Deciders: aimd54

## Context

`intake` and `web` are meant to run in Kubernetes: teams come from
namespaces, and senders present ServiceAccount tokens. Without manifests
each operator works out alone the settings that make it safe: the pod's
security, the tokens, what may connect, and how pods are replaced without
losing an event, since most senders send one only twice (docs/senders.md).

Two mistakes would do harm and look like success. `web` without a login
shows every team's names to whoever reaches it (ADR-0014). And the
configuration file is not secret, so a password written into it ends up
where many can read it.

## Decision

- A Helm chart, `charts/saravus`, with a Deployment for `intake` and one for
  `web`. It needs Kubernetes 1.30, whose pods can wait before they stop.
  `relay` is not in it: it runs in Trino's pod (docs/trino.md).
- `intake` has two replicas, spread over nodes, and a disruption budget of
  one. `web` has one, which is not a value: its sessions are in memory. It has
  no budget, which would block the drain of its node.
- An update starts a new pod before it stops an old one. A stopping pod
  waits 5 seconds first, so that its Service has stopped sending to it.
- The configuration file is one value, a text, written whole into a
  ConfigMap. Its checksum is on the pods, so a change restarts them. The
  chart reads the file only to refuse a mistake.
- The chart creates no Secret, and no value takes one. The database URL and
  the secret of `web`'s client are in Secrets that exist already.
- Each role has a ServiceAccount, without the automatic token and without
  any rights. `intake` mounts a token for the API server, to fetch the keys
  that senders' tokens are signed with. `web` mounts the tokens listed under
  `web.tokens`, each for one audience.
- Pods meet the restricted pod security profile.
- A network policy for each role is on by default and lets in only the
  namespaces listed, none at first. What the roles may reach is not
  restricted unless rules are given, since only the operator knows the
  addresses.
- Services are of the type ClusterIP and lead to the role's port alone. An
  HTTPRoute for each role is optional. That of `intake` carries only the path
  events are sent to.
- Values are refused with a reason when they cannot work or would expose
  something: a route to `web` while the configuration has no login, a route
  that names no listener of its gateway and would join one without TLS, a file
  named in the configuration that `web` does not mount, a value the schema does
  not know, and one left blank. Helm drops a blank value together with its
  default, so a blank `networkPolicy` would read as off.
- The configuration is searched for common mistakes: a URL with credentials,
  and a setting whose name says that it holds a secret. That is no guarantee.
  A secret in another form is not found, and the file has to be kept free of
  them by whoever writes it.
- No refusal repeats a value, since it may be a secret put in the wrong
  place. The schema therefore checks shapes only: its errors quote the text
  that a pattern refuses.
- The alert rules are those of `alerts/saravus.rules.yaml`, through a link
  that Helm follows when it packages the chart.
- `make chart-check` renders the chart and is part of `make check`. `make
  chart-e2e` installs it in a kind cluster.

## Alternatives

- **Kustomize, or plain examples:** nothing would refuse a route to a `web`
  without a login.
- **A value for each key of the configuration file:** the chart would have to
  follow every change of the file, and ADR-0007's refusal of unknown keys
  would be written twice.
- **Letting the chart create Secrets from values:** the values, and Helm's
  own record of the release, would then hold them.
- **Migrating in a Helm hook, with a second database role:** `web` could then
  have fewer rights. It adds a role to manage, and ADR-0026 already lets
  every process migrate safely.
- **A second copy of the alert rules in the chart:** the two would drift.
- **No network policy by default:** a cluster would be open until someone
  thought of it. With one, a first install works for nobody until its
  namespaces are listed, and the notes that Helm prints say so.

## Consequences

- A lost node takes `web`'s only pod with it. Nobody can open the interface
  until Kubernetes starts another, and everyone logs in again; events are
  still recorded.
- A restart of `web`, by an upgrade or a new configuration, ends every
  session. Browsers log in again.
- The policies hold only where the cluster's network plugin enforces them, and
  pods on their node's own network may connect all the same. Nothing in the
  chart can tell.
- A gateway that is not in a pod of a namespace, such as one on the host's
  network, needs a policy of the operator's own. Policies add up.
- TLS ends at the gateway, so tokens cross the cluster's network in clear
  between it and the pods.
- A Secret that changes does not restart the pods. The files `web` mounts are
  read again; the database URL is not.
- `web`'s database role can change tables.
- A checkout without symbolic links has no alert rules in the chart, and a
  render that asks for them fails.
