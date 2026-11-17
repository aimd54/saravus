# ADR-0007: Configuration in one file, the database URL apart

- Status: accepted
- Date: 2026-11-08
- Deciders: aimd54

## Context

Intake needs the issuers it trusts, the patterns that name teams and its
limits; web needs the same patterns later for visibility; the Helm chart
will render all of it. The database URL carries a password.

## Decision

- One YAML file, given with `--config`, read once at start. Unknown keys
  are refused, and every error is listed at once.
- The database URL is read only from `SARAVUS_DATABASE_URL`, so the file
  can be a ConfigMap and the URL a Secret.
- Ownership patterns are regular expressions. A workload's namespace, a
  person's group and a person's job namespace must match a pattern
  whole; a dataset's `namespace/name` matches wherever the pattern
  finds it, so a dataset pattern starts with `^`. The first that
  matches names the team, with `$1` and so on taken from it. An issuer
  must use https, except on a loopback address.
- `docs/saravus.example.yaml` documents every key, and a test loads it.

## Alternatives

- Flags and environment variables only: no file, but nested issuer
  settings become awkward repeated flags.
- JSON: no dependency, and harder to write by hand with comments.

## Consequences

- One YAML library in the module graph.
- A changed file takes effect on restart.
