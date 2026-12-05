# ADR-0004: OpenLineage intake

- Status: accepted
- Date: 2026-11-08
- Deciders: aimd54

## Context

saravus draws journeys from OpenLineage events that engines send over
HTTP. An event must be checked before it changes anything, recorded
once however often it is sent, and answered only once it is stored, so
that a sender that sees success can forget it. OpenLineage publishes a
Go SDK, but its event types live in a package that imports the SDK's
transports, and through them Google Cloud's client libraries: a program
that only decodes a run event grows from 2.6 to 16 MB.

## Decision

- `POST /api/v1/lineage`, the path OpenLineage's HTTP transport uses by
  default, takes one event per request.
- Each body is checked against the specification's JSON schema, embedded
  from spec 2-0-2 and compiled at start with formats asserted. Nothing is
  fetched at runtime.
- saravus declares the event envelope itself, field for field from the
  schema, and decodes facets with the SDK's `pkg/facets` types, which
  import nothing outside the standard library. Each facet is decoded on
  its own: one of an unexpected shape is dropped and logged, and the
  event is kept. A test pins the envelope to the schema, and another
  fails if the binary links the SDK's event or transport packages.
- An event repeating the same run, transition and time (or, for a job or
  dataset event, the same job or dataset and time) is recorded once; the
  repeat is answered as a success, unless another team owns its job.
- A run's outcome and every "last seen" time come from event times, so an
  older event arriving later never overwrites a newer one, and replaying
  events changes nothing already recorded.
- Answers: 200 when stored or already stored; 400 when the schema
  refuses the body or it cannot be read; 401 for a missing or invalid
  token; 403 when the sender may not send for the job or another team
  owns it; 408 when the body takes longer than 30 seconds to arrive; 409
  when the run is already recorded under another job; 413 above the size
  limit; 415 for a body that is not JSON; 429 above the sender's rate;
  500 when the store refuses the event for another reason; 503 when the
  store or an issuer's keys cannot be reached, with `Retry-After`.

## Alternatives

- The SDK's event types: the same decoding, 13 MB more binary and some
  two hundred more packages to track for vulnerabilities.
- No SDK at all: the facets saravus reads would be written by hand, and
  drift from the specification's generated types.
- Validating against the schema only, without decoding facets one by
  one: one malformed custom facet would cost the whole event.

## Consequences

- The envelope changes only with a new specification version, which
  arrives as a new embedded schema and a new record.
- Facets saravus has no type for are kept only in the raw event.
- `saravus replay` sends files through this same route, so a replayed
  event passes the same checks as a live one; it reads `.json` and
  `.ndjson` files.
