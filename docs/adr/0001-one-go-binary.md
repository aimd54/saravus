# ADR-0001: One Go binary with the interface embedded

- Status: accepted
- Date: 2026-10-31
- Deciders: aimd54

## Context

saravus has an intake that receives OpenLineage events, a journey API
and a web interface. It must be simple to run beside one Postgres
database, and OpenLineage publishes a Go SDK with the spec's types
(`client/go`, tag `client/go/v1.54.0`).

## Decision

saravus is one Go binary, built with CGO disabled, with the built web
interface embedded through `go:embed`. The same image runs in two roles,
`intake` and `web`, chosen by subcommand.

## Alternatives

- Python: a second release toolchain beside the Go one.
- A TypeScript server: a second runtime in the image.
- Serving the interface separately: a second artifact to version and
  deploy together with the API.

## Consequences

- One static binary per platform, and one image.
- The interface's build runs before the Go build; `make build` orders
  them. Without it, the binary serves a page saying the interface is not
  built.
- The binary's licence obligations include the interface's bundled
  dependencies, served at `/licenses.md`.
