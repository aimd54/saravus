# Contributing to saravus

## Commits

- Sign off every commit (`git commit -s`): the Developer Certificate of
  Origin, <https://developercertificate.org/>.
- Conventional Commits, scoped by area: `feat(web): ...`,
  `fix(server): ...`, `build: ...`, `ci: ...`, `docs(adr): ...`.
- Linear history: rebase, never merge.
- `make check` passes on every commit.

## What is accepted

- Issues, about any part.
- Changes to `senders/`, `charts/` and `alerts/`, under Apache-2.0. The
  sign-off is enough.
- Changes to the rest are not accepted for now. It is under the AGPL, and may
  be offered under a commercial licence too one day, which takes the right to
  license all of it. Open an issue that describes the change instead.

[LICENSING.md](LICENSING.md) says what is under which licence.

## Layout

- `cmd/saravus`: the binary.
- `internal/`: the Go packages, one concern each. Among them,
  `internal/lineage` parses OpenLineage events, `internal/store` records
  them, `internal/intake` receives them, and `internal/fixtures` holds
  the events engines were recorded sending, and a few written by hand.
- `senders/`: the token providers that engines load, in Java and Python.
- `charts/saravus`: the Helm chart.
- `alerts/`: the Prometheus alert rules, and their tests.
- `web/`: the interface (React, TypeScript, Vite), embedded into the
  binary by `web/embed.go`.
- `docs/adr/`: decision records; `docs/architecture.md`: how the parts
  fit together.

## Building and testing

- `make check` runs every gate: formatting, vet, lint, tidiness, the
  attribution file, licence headers, Go tests, the interface's lint, type check, tests
  and build, the embedded fonts' licences, and the Markdown lint.
- `make check` also runs `make test-postgres`, which starts Postgres in
  a container pinned by digest, runs the tests tagged `postgres`, and
  removes it. Docker is needed.
- `make check` also runs `make alerts-check`, which checks the alert rules
  in `alerts/` and runs their tests with `promtool`, in a container pinned
  by digest in the Makefile. A new alert needs a test there and a heading
  in `docs/metrics.md`.
- `make check` also runs `make chart-check`, which lints the Helm chart in
  `charts/saravus`, runs the tests in `hack/chart` over what it renders, and
  checks that against the schemas of Kubernetes. The tools run in containers
  pinned in `hack/chart/pins.env`.
- `make chart-e2e` builds the image, installs the chart in a kind cluster of
  its own with the release before, and upgrades it while events flow. It needs Docker and takes a few
  minutes. CI runs it, and `make check` does not. Run it after changing the
  chart, how a role starts or stops, or a pin in `hack/chart/pins.env`.
- `make check` also runs `make senders-check`, which builds and tests the
  token providers in containers pinned in `senders/pins.env`, and leaves
  them in `senders/build/dist/`. The OpenLineage version there and in
  `hack/characterize/pins.env` moves together.
- `make characterize` records what Flink, Airflow, Spark and Trino send
  through OpenLineage, in containers, and replaces the recordings in
  `internal/fixtures/recorded/` and `docs/characterization.md`. It needs
  Docker and takes a few minutes, more the first time, when it builds
  Polaris and downloads the engines. Run it through `mise exec --` after
  changing any pin in `hack/characterize/pins.env`, and commit the new
  recordings with the pin: `make check` fails while the two differ.
  `docs/links.md` names versions too: after a new one, read its paths again
  in that tool's source. So does the table of tested tools in
  `docs/compatibility.md`, which a test compares with the pins.
- `make characterize-answers` records what VictoriaMetrics, vmalert and
  Polaris answer while a Flink job runs, and replaces
  `internal/fixtures/answers/`. Run it too after changing a pin in
  `hack/characterize/pins.env` or `hack/characterize/answers/pins.env`.
- `make characterize-identity` records what Keycloak, in a kind cluster
  of its own, answers when a client that authenticates with a
  ServiceAccount token exchanges a person's token, and replaces
  `internal/fixtures/identity/`. It needs Docker and mise. Run it after
  changing a pin in `hack/characterize/identity/pins.env`.
- `make characterize-tokens` checks, in containers, that Spark, Flink
  and Airflow load the token providers in `senders/` by class name and
  read the file again after it has changed. Each engine then sends to
  `saravus intake` with signed tokens that expire and are renewed. It
  writes nothing into the repository; `ENGINES=spark` runs one engine. Run
  it after changing a provider, or the pin of an engine or of OpenLineage
  in `hack/characterize/pins.env`.
- `make characterize-ends` records how a cancelled, a failed and a
  finished Flink job end with checkpoint tracking off, and replaces
  `internal/fixtures/ends/`. Run it after changing the pin of Flink or of
  its OpenLineage jar.
- `make characterize-outages` checks, in containers, which events reach
  a server that answers 503 or 429 or refuses connections for a while,
  and prints how long that holds each engine. It takes about 45 minutes and
  fails when an outcome differs from
  `hack/characterize/tokens/outage.txt`; `ENGINES=spark` runs one engine.
  Run it after changing the pin of an engine or of OpenLineage.
- `make characterize-both` checks, in containers, what reaches each of two
  destinations when one of them fails, then has each engine send to
  `saravus intake` and to Marquez with each stopped in turn. It takes about
  45 minutes and fails when an outcome differs from
  `hack/characterize/tokens/both.txt`; `ENGINES=spark` runs one engine.
  Run it after changing a provider, or the pin of an engine or of
  OpenLineage.
- `make characterize-trino` records what Trino's HTTP event listener
  sends for writes, failures, an Airflow task and Superset's dashboards,
  and replaces `internal/fixtures/listener/`. It needs Docker, about
  4 GB of memory and several minutes. Run it through `mise exec --`
  after changing a pin in `hack/characterize/listener/pins.env`, or the
  pin of Trino, Airflow or Go in `hack/characterize/pins.env`.
- `make build` builds the interface, then the binary into `bin/`.
- `make image` builds the image into the local Docker as `saravus:dev`, for
  the machine's own architecture; `PLATFORM=linux/arm64` and `IMAGE=...`
  choose others. `make image-check` then checks it: its user, its labels, a
  named time zone without the base image's zone data, and that it serves
  the interface with a read-only root and no capability. CI runs both, on
  amd64 and arm64, and `make check` runs neither.
- `make release-snapshot` builds what a release holds, under a version that
  names the commit: the archives, the image for both platforms, the chart, the
  token providers, the bills of materials and `checksums.txt`. It checks them,
  pushes the image and the chart to a registry that it starts and removes, and
  publishes nothing. It needs Docker, Node and jq, and takes several minutes.
  A pull request that touches the release runs it. The pins are in
  `hack/release/pins.env`.
- `make e2e-web` runs the Playwright suite in its pinned container
  image, which is also what CI runs, so screenshots match.

## Tests

- Assert the state that must be present, never only the absence of an
  error.
- See every new test fail once before trusting it.
- Screenshots are approved images: update them with
  `make e2e-web E2E_ARGS=--update-snapshots` and review the diff.

## Migrations

The files in `internal/store/postgres/migrations` run in the order of their
numbers. While they do, and until every process is replaced, the release
before goes on using the same database.

- A release adds, and the next minor release removes what the one before
  stopped using. A release then runs on the schema of the next one.
- Each file states the lowest migration a binary must know to run on a
  database that has this one, on a line of its own:
  `-- migrate: needs 10`. A file that breaks every earlier binary gives its
  own number. The migrator refuses a file after 0010 without that line.
- A file locks at most one table that was there before it. `make
  test-postgres` fails on one that locks two: split it. Adding or dropping a
  foreign key locks both of its tables.
- An index on a table that can be large is built in a file of its own, with
  `-- migrate: no transaction`, that holds one `CREATE INDEX CONCURRENTLY`
  under a name not in use. Postgres cannot do that on a partitioned table.
- A file never changes once a release has it.

## Releases

`.github/workflows/release.yml` publishes a tag `vX.Y.Z` or `vX.Y.Z-rc.N`.

A release needs all of this in the settings of the repository:

- It is public.
- **A tag ruleset restricts the creation, the update and the deletion of `v*`
  to the maintainers.** The workflow and its gate run as they are in the tagged
  commit. Whoever can push such a tag can put it on a commit without the gate
  and publish from it, so the gate only catches mistakes.
- **Immutable releases are on.** Without them the files and the tag of a
  published release can still be changed.

Then, for each release:

1. Start `ci.yml` by hand on the commit of `main` to release, and wait until
   every job has passed. The checks of `docs.yml` and `codeql.yml` must have
   passed on it too.
2. Push the tag. The gate in `hack/release/gate` stops the release of a
   private repository, of a commit that is not on `main`, and of one where a
   check of its list is missing or ended in anything but success, a skipped one
   included.
3. The release is a draft until every file is attached and signed, and is
   published last.
4. After the first release of a minor version, and before the next migration,
   put the digest of its image in `RELEASE_BEFORE` of `hack/chart/pins.env`.

If a release fails after its image was pushed, delete the draft and take a new
version: a version is never pushed twice. If it stops because it "cannot tell
whether" the image exists, nothing was pushed: delete the draft, and run the
job again once the registry answers. A new job in one of those workflows has to
join the list, or a test fails.

## Source headers

Source files, workflows and the Makefile start with these two lines, after a
shebang or a doctype:

    Copyright The saravus Authors
    SPDX-License-Identifier: AGPL-3.0-only

In `senders/`, `charts/` and `alerts/` the second one is:

    SPDX-License-Identifier: Apache-2.0

The migrations up to 0012 keep Apache-2.0 too, since a file that a release has
never changes.

`make headers-check`, a part of `make check`, fails on a header that is
missing or not that of its folder. Files that hold no comments, such as JSON,
that are generated, or that a program recorded need none. `hack/headers` lists
the kinds of file with a header and without; a new kind fails until it is in
one of the lists. Third-party files keep their own notices.

## Decisions

A decision that binds more than one component or a public interface, is
costly to reverse, or departs from an upstream default gets an ADR in
`docs/adr/`, with a line in its index.
