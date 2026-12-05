# ADR-0008: A quiet stream, and a store that cannot be reached

- Status: accepted
- Date: 2026-11-08
- Deciders: aimd54

## Context

ADR-0003 streams a journey once on connect and once per refresh. Over
recorded journeys, refreshes follow events, and a quiet hour is normal.
A browser cannot tell a quiet stream from one whose server stopped
without closing the connection, so such a view read "live" forever.
And with a store, a journey can fail because the database cannot be
reached, which must not read like a missing hop or a bug, nor leave a
stale journey looking current.

## Decision

- This extends ADR-0003. The live stream also sends a named `alive`
  event every 10 seconds (`--alive-every`), carrying the time and the
  interval in whole seconds: `{"at":"...","everySeconds":10}`. It is
  part of the wire format, pinned and decoded like the journey.
- The interface treats a stream that sends nothing for two and a half
  intervals as stopped: it reads "reconnecting" and opens the stream
  again through a plain request. Before the first `alive` event it
  assumes 10 seconds.
- When the store cannot be reached, every journey route answers 503 with
  `{"error":"the store cannot be reached"}` and `Retry-After`, and the
  stream ends with a `failed` event carrying status 503. The interface
  keeps the journey on screen with a banner saying the store cannot be
  reached and when the journey was observed, and asks again on the same
  schedule as a refused stream. `/readyz` answers 503 meanwhile.

## Alternatives

- SSE comments as a heartbeat: invisible to `EventSource`, so the page
  could not see them.
- A client timeout on the refresh interval: the refresh interval is the
  server's to choose, and with events driving refreshes there is none.
- Closing and reopening streams on a timer: a reconnect every few
  minutes for every open view, and still no signal in between.

## Consequences

- One small event per open view every 10 seconds.
- A 503 without a JSON error, as from a proxy, still reads as a failed
  request, not as the store.
