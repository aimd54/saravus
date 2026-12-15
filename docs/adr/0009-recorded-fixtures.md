# ADR-0009: Recorded events from a harness, tied to their pins

- Status: accepted
- Date: 2026-12-06
- Deciders: aimd54

## Context

saravus builds journeys from what engines send through OpenLineage, and
that is not always what the specification or an integration's
documentation suggests: which facets an engine sends, how it names a
table, what it calls a job, which run states it reports. Events written
by hand from the specification describe what saravus expects, not what
it will receive. A description of behaviour made once goes stale on the
next release.

## Decision

We will record what unmodified engines send and test against the
recordings:

- a Docker Compose harness in `hack/characterize/` runs the object store,
  an Iceberg REST catalog, Kafka and the engines, every image and
  artifact pinned in `pins.env`, and plays a small version of the
  scenario, failures included;
- engines send to a recorder that saves each request byte for byte and
  answers 200, so neither saravus's intake nor its answers shape what is
  recorded;
- the recordings live in `internal/fixtures/recorded/` with a manifest of
  their pins and digests, and `docs/characterization.md` is generated
  from them;
- `make characterize` records by hand; `make check` verifies the
  recordings against the pins, their digests and the generated document,
  without starting a container, so a pin cannot move without a new
  recording;
- a recording is installed only when every engine has ended a run, a
  Spark run names its Airflow parent, and a search for the
  workstation's username, home, hostname, kernel release and addresses
  finds nothing.

## Alternatives

- **Events written by hand:** quick, but they record expectations.
- **Recording in a running platform:** closest to production, but the
  recording would depend on a platform being up, and re-recording after
  a version change would wait on it.
- **Recording through saravus's intake:** one component fewer, but a
  check intake fails would turn a recorded event into a refused one, and
  the engines would see saravus's answers rather than a neutral one.
- **Running the harness in CI:** strongest, but slow and fragile on every
  change.

## Consequences

- Tests and journeys rest on events a real engine sent, at named
  versions.
- A pin change shows a change of behaviour as a diff of the recordings
  and of `docs/characterization.md`.
- Recording takes a few minutes once the images are built, and needs
  Docker; it runs by hand.
- The harness is not a production platform: its catalog, store and
  configuration are the smallest that work, and a platform's own
  configuration can change what an engine sends. A recording made on
  the platform itself is the confirmation.
