# Architecture

saravus shows the journey of data through a lakehouse, live, from a
dashboard or a table back to its sources. Each hop on that journey shows
its current state and the evidence behind it. This document describes
what exists today: one Go binary that serves a journey API and a web
interface over scripted journeys.

The decisions behind these parts are in [docs/adr](adr/README.md).

## The binary

saravus is one static Go binary, built with CGO disabled, with the built
interface embedded through `go:embed` (`web/embed.go`). `make build`
builds the interface first, then the binary into `bin/`. A binary built
without the interface answers every page with status 503 and a message
saying how to build it.

It has two commands today:

- `saravus version` prints the version, commit and build date.
- `saravus demo` serves the interface and the API over scripted journeys,
  with no cluster and no database.

`saravus demo` takes these flags:

| Flag | Default | Meaning |
|---|---|---|
| `--addr` | `127.0.0.1:8080` | address to listen on |
| `--step` | `0` | timeline step to start at: 0 before the nightly run, 1 failed, 2 recovered |
| `--advance` | `true` | move along the timeline, looping |
| `--advance-every` | `4` | refreshes per timeline step |
| `--refresh` | `15s` | how often open views are refreshed |

The demo holds four scenarios: an incident that fails and recovers on the
timeline, a large journey with long names, a degraded journey with
missing evidence and a dated known failure, and a table with no lineage.

[ADR-0001](adr/0001-one-go-binary.md) gives the binary two roles chosen
by subcommand, `intake` and `web`. Neither exists yet; they arrive with
the OpenLineage intake and the store.

The licences of the packages bundled into the interface's scripts are served
at `/licenses.md`, a file Vite writes during the build. `NOTICE` reproduces
the NOTICE files of the Go modules linked into the binary, and names the
embedded fonts and elkjs's source; `hack/gennotice` generates it, and `make
notice-check` fails when it no longer matches the module graph. The fonts'
licence text is not in the binary yet, and joins it with the release
packaging.

## The journey API

| Route | Answer |
|---|---|
| `GET /healthz` | `ok` as plain text |
| `GET /api/v1/journeys` | the home view: dashboards and end tables, worst first |
| `GET /api/v1/journeys/{id}` | one journey as JSON |
| `GET /api/v1/journeys/{id}/live` | the same journey as Server-Sent Events |
| `GET /api/v1/hops/{id}/history` | one hop's full history, newest run first |

Any other path under `/api/` answers 404 as JSON. Every other path serves
the interface: a file from the build if one matches, else `index.html`,
so deep links load the page.

Both journey routes take `direction` (`upstream`, the default,
`downstream` or `both`) and `depth` (a whole number from 1 to 10, default
3). Anything else answers 400. A hop that does not exist answers 404.

### The document

A journey holds its `root`, `direction`, `depth`, `observedAt`, `hops` and
`edges`. A hop has a role drawn as its silhouette (`dataset`, `job`,
`dashboard`, or `collapsed` for another team's part) and a kind drawn as
its icon. It also has a state (`ok`, `late`, `failed`, `unknown`), one
figure, its evidence (source, observation time, summary), and the detail
an unfolded card shows. A hop is `ok` only on evidence; without evidence
it is `unknown`, with the reason in its figure. An edge's flow is `idle`,
`flowing` or `missing`.

Times travel as absolute instants. The interface measures relative times
against the journey's `observedAt`, so a journey reads the same however
late it is drawn.

### Server-Sent Events

`/live` sends a `journey` event on connect and one per refresh, each
carrying the whole document. When a refresh fails, it sends a `failed`
event with the message and the status a plain request would have got,
then closes; the client closes its `EventSource` and asks with a plain
request. A dropped stream is the `EventSource`'s to reconnect. When the
browser gives up because the connect was refused, the client falls back
to a plain request at once, then after 3 seconds, doubling up to 30
seconds, until a `journey` event resets the count.

### The contract

The types in `internal/journey` are the wire format. Golden files in
`internal/demo/testdata` pin the JSON of the journeys, summaries and
history, and `internal/journey/testdata/wire.json` lists every enum and
field. The interface's contract test (`web/src/api/contract.test.ts`)
reads the same files, and its decoder refuses any field it does not know.
A change to the document fails on one side of the wire until both agree.

### Source

The server reads journeys through the `Source` interface in
`internal/server`: `Journey`, `Summaries`, `History` and `Subscribe`, the
last of which tells a stream when to refresh. `internal/demo` is the only
implementation today. The server validates what a source returns before
answering, so an invalid journey answers 500 and is logged.

## The interface

### The stack

React and TypeScript, built by Vite. React Flow draws the canvas, with
saravus's own node and edge components; ELK computes the layout in a web
worker. Tailwind CSS handles layout over CSS custom properties, and the
graph's own styles are plain CSS. The icons are lucide's. The fonts are
the latin subsets of Atkinson Hyperlegible Next and Mono, embedded, so
nothing is fetched from another origin. A small router over the History
API serves three pages: home, a journey and a hop's full history.

### Tokens and the two switches

`web/src/styles/tokens.css` holds the colours, fonts, durations and
easings as custom properties. Colour means state, and the one accent means
flow. Two attributes on `<html>` switch everything else:

- `data-theme` is `dark` or `light`. Dark is the default; a person's
  choice is kept in `localStorage`.
- `data-motion` is `on` or `paused`. `prefers-reduced-motion` sets the
  default and the motion button flips it. It pauses movement only: data
  keeps updating while movement is paused.

### The card

A card is 148 by 64 pixels and unfolds in place to 420 by 448. Its
silhouette is an SVG path chosen by role, so outlines follow the shape: a
rounded rectangle for a dataset, a chevron for a job, a page with a folded
corner for a dashboard, and a hatched box naming the team for another
team's part. A job's notch and point flatten as it unfolds, since on a tall
side they would read as a dent and a bump, so an edge enters an unfolded job
on its straight side. A long name is shortened in the middle, since an identifier's
ends tell similar names apart, and the full name stays in its title.

State never rests on colour alone:

- each state has its own glyph (a filled dot, a triangle with `!`, a
  diamond, a hollow ring) beside its word;
- `late` and `failed` also carry a tint and a heavier outline, 1.5 and 2.5
  pixels;
- below 60% canvas zoom, a state other than `ok` also shows its glyph as a
  badge, a constant 14 pixels on screen;
- a hop downstream of a late or failed one has a dashed ring and an "at
  risk" tab that moves the view to the cause. With the cause outside the
  walk, the tab takes an upstream walk one depth further, or else opens the
  hop's own upstream journey at the greatest depth;
- a `+n` chip counts the neighbours a greater depth would show and expands
  the depth by one. A neighbour the walk could never reach, such as a table
  fed by the same job as one on an upstream walk, is not counted. At the
  greatest depth, 10, the chip still counts but does nothing.

An unfolded card shows the team, the status and reason, the recent runs,
the cadence, the key numbers, each piece of evidence with its source and
age, what the hop reads and writes, links out, and a way to its full
history.

### Edges and motion

An idle edge is a grey line. A flowing edge is the accent colour with
droplets 26 pixels apart moving at 36 pixels a second. A missing write is
dashed in the failed colour with a ✕ at its middle.

A card unfolds in 220 milliseconds and folds in 180. A hop whose state
changes ripples for 600 milliseconds, and the live dot beats once per
refresh. With motion paused, the droplets stop, layout changes apply at
once and the ripples do not show.

### The layout and the anchoring rule

ELK's layered algorithm lays the journey out left to right, with model
order keeping hops in the journey's order within a layer, so a layout run
again on the same journey puts every hop back where it was. It runs only
when the journey's hops or edges change or a card unfolds or folds, never
for a state change, so a live update leaves every card in place.

When the layout does change, one card stays where it is: the card just
toggled, else the first open card on screen, else the root. Its left
middle point holds still and everything else moves around it, so an update
that adds a hop leaves the first open card where it is. Cards tween to their
new places.

Unfolding can push the root off the canvas. If the root was in view when
the card was opened, the view pans once, after the tween, by the least
that brings the root back, never pushing the opened card out.

### The URL as the journey's state

A journey's whole view is in its URL:

    /journey/<id>?direction=upstream&depth=3&open=<hop>,<hop>

`direction` and `depth` choose the journey, and `open` lists the unfolded
cards. Changes to these replace the current history entry; an at-risk tab that
opens the hop's own journey adds one. A full-history page
keeps the journey's URL in `from` and returns to it, open cards included.
The zoom and pan are not in the URL; the page keeps them while it stays open
and restores them once on that return, by the link or the browser's Back.
Esc folds every open card. The rail's "current journey" button returns to
the last journey viewed in the tab.

### Degraded states

- **Loading:** "Loading the journey…".
- **No such hop:** the page says so and links back to the journeys.
- **No lineage yet:** the single hop is drawn, with a banner saying no
  lineage has been reported.
- **Connection lost:** the journey stays on screen with a banner over the
  canvas, moving no card, giving its observation time, and the live indicator
  reads "reconnecting" until the next event.
- **Failed:** the page gives the message. A layout that fails, or a layout
  worker that does not load, says so in a banner over the canvas.
- **Missing evidence:** the hop is grey and `unknown`, with the reason in
  its figure. A known failure stays as a dated observation.

## Tests

- **Go.** `internal/journey` tests the walk and validation, and pins the
  wire description. `internal/demo` pins the scenarios' JSON in golden
  files. `internal/server` tests the routes, the stream and its failure
  event, the headers, and serving the interface. `internal/cli` tests the
  commands. `go test -race` runs them all.
- **Interface.** Vitest and Testing Library, in jsdom, test the decoder
  against the Go side's golden files, the tokens' values, the silhouettes'
  geometry, the cards and their cues, the layout and anchoring, the live
  hook's fallbacks and backoff, and the shell.
- **End to end.** Playwright runs the built binary as a real demo: one
  held at the failed step and one moving on the timeline. It covers
  unfolding and folding by mouse and keyboard, the chips and the at-risk
  tab, the keyboard's reach and its focus mark, selecting text in a card,
  the return from full history, the degraded states, a stopped and a refused
  server, a layout worker that does not load, the large journey, ripples and
  the live dot, and the motion button with data still updating. Screenshots of the incident, folded and unfolded in both
  themes with reduced motion, must match the approved images exactly,
  with only the live indicator masked.

Screenshots depend on the browser and its fonts, so they run in a pinned
image, `mcr.microsoft.com/playwright:v1.64.1-noble`. `make e2e-web` builds
on the host and runs the suite in that image. `make check` runs every other
gate and does not run this suite.

### CI

Four workflows are in `.github/workflows`: `ci.yml`, `codeql.yml`,
`docs.yml` and `scorecard.yml`, with Dependabot configured beside them.
`ci.yml` and `docs.yml` together run the same gates as `make check`, split
into jobs; `ci.yml` adds a vulnerability scan and the Playwright suite in
the pinned image, where that job also builds the binary.

## Measured sizes

From one build on 2026-11-05, with Go 1.27.3 and Node 26.12.1 on Linux
x86_64, the binary built by:

    CGO_ENABLED=0 go build -trimpath -ldflags '-s -w -X ...'

| What | Bytes |
|---|---:|
| `bin/saravus` | 9 818 272 |
| The built interface, `web/dist/app` | 2 201 500 |
| Of which `assets/` | 2 166 019 |
| ELK worker script | 1 631 868 |
| Application JavaScript | 449 128 |
| Stylesheet | 33 275 |
| Atkinson Hyperlegible Next, latin, woff2 | 33 996 |
| Atkinson Hyperlegible Mono, latin, woff2 | 17 752 |
| Both JavaScript files, each `gzip -9` | 613 701 |

The server does not compress its answers, so a browser fetching directly
from the binary receives the uncompressed sizes. The gzip figure shows what
a compressing proxy in front of it would send.

The same build's layout time, for the large demo journey at depth 10 (26
hops, 29 edges) in headless Chromium 156, timed from the message to the ELK
worker to its answer on one machine:

| Layout | Three runs, milliseconds |
|---|---:|
| First after loading the page, in a new worker | 125, 129, 135 |
| After unfolding one card, in the same worker | 28, 27, 30 |

These times come from a single machine, so they give a sense of scale rather
than a limit. The largest journey timed so far has 26 hops.
