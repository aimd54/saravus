# ADR-0006: Senders' tokens and ownership

- Status: accepted
- Date: 2026-11-08
- Deciders: aimd54

## Context

Lineage is what senders claim. A claim must name the team that made it,
a job must not be claimable by another team, and no static secret should
be needed to send. Engines run as Kubernetes workloads; notebook
sessions send with the person's own token.

## Decision

- Every sender presents a bearer token from a configured issuer, for
  saravus's audience. The token is verified offline: its signature
  against the issuer's published keys, fetched once and again only when
  a token names an unknown key, at most every 30 seconds whether the
  fetch succeeds or fails, or read from a file; its issuer, audience and
  times. RS256 and ES256 only.
- When an issuer's keys cannot be fetched, intake answers 503, not 401,
  so the sender retries instead of dropping the event.
- A workload's jobs belong to the team its namespace names through the
  configured patterns, whatever the event's own job namespace says. The
  token's subject must be a ServiceAccount of that namespace.
- A person's job belongs to the team its job namespace names, and only
  if one of the person's groups names the same team; otherwise the event
  is refused.
- A dataset belongs to the team its namespace and name name; one no
  pattern names is `unowned`.
- A job's team is fixed by its first event: an event for that job from
  another team is refused with 403 and changes nothing. Every edge is
  therefore a claim by the job's own team.

## Alternatives

- Static API keys per sender: a secret per sender to rotate and protect.
- Ownership from OpenLineage's ownership facets: the sender's own claim,
  which any sender could set.
- Token review against the API server for every event: a call per event
  and a dependency on the API server's availability.

## Consequences

- Trino and Superset act for many teams; their ownership rules arrive
  with the sidecar and the event logger that send for them.
- A pattern change does not move a job already recorded; a dataset's
  team follows the patterns on its next event.
- Visibility must not rest on these claims; it is checked separately.
