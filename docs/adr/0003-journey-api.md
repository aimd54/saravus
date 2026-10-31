# ADR-0003: The journey API, JSON with Server-Sent Events

- Status: accepted
- Date: 2026-10-31
- Deciders: aimd54

## Context

The interface shows one journey at a time and keeps it current: run
events change states as they arrive, and metrics, alerts and snapshots
are re-read every 15 seconds while someone is viewing. The server holds
every rule (the walk, health, what a person may see), so the browser
only draws.

## Decision

- `GET /api/v1/journeys/{id}?direction=&depth=` answers with the whole
  journey as JSON, and `GET /api/v1/journeys/{id}/live` streams the same
  document as Server-Sent Events, once on connect and once per refresh.
- When a refresh fails, the stream sends a `failed` event carrying the
  message and the status a plain request would have got, as
  `{"error":"no such hop","status":404}`, and then closes. On that
  event the client closes the `EventSource`, which would otherwise
  reconnect after the retry delay, and falls back to a plain GET for
  the same answer. The name keeps it apart from the `error` event an
  `EventSource` fires for its own connection errors.
- A dropped stream is the `EventSource`'s to reconnect, and the view
  reads "reconnecting" until the next event. When the browser gives up
  instead, because the connect itself was refused, the client also
  falls back to a plain GET: at once after the first refusal, then after
  3 seconds, doubling with each further refusal in a row up to 30
  seconds, showing the journey it has as reconnecting meanwhile. The
  first `journey` event resets the count, so a server that restarts is
  asked again at once, and one that stays down is not asked in a loop.
- The document is the journey types in `internal/journey`. Golden files
  in `internal/demo/testdata` pin its JSON, and the interface's decoder
  is tested against the same files, refusing any field it does not know.
- Relative times are sent as absolute instants and measured by the
  interface against the journey's `observedAt`, so a journey reads the
  same however late it is drawn.
- Journeys come from a `Source` interface: the scripted demo first, the
  store next.

## Alternatives

- WebSockets: two-way, which nothing here needs, and harder to pass
  through proxies than a plain streamed response.
- Sending only what changed: smaller messages, but a client that misses
  one is wrong until the next full load; journeys are small enough to
  send whole.
- Polling: simpler, but a run event would wait for the next poll.

## Consequences

- One document shape to test, on both sides of the wire.
- A reconnecting browser gets the current journey on its first event,
  with nothing to replay.
- Every refresh re-sends the journey; at 50 hops that is a few tens of
  kilobytes every 15 seconds per open view.
