# ADR-0040: Intake fetches the issuers' keys before its first event

- Status: accepted
- Date: 2026-12-28
- Deciders: aimd54

## Context

ADR-0006 has `intake` fetch an issuer's keys when a token names one that it
does not hold, at most every 30 seconds whether the fetch succeeds or fails. A
pod that has just started holds none, so its first event waits for a fetch,
and one failure refuses every event for 30 seconds. Most senders give up
sooner and lose the event.

One lost packet is enough. A fetch may take 5 seconds, and Go's resolver waits
as long before it asks a name server again. With `timeout:2` among the
resolver's options, it asks again after 2 seconds and the fetch succeeds.

The limit protects the issuer: naming a key takes no valid token, so anyone
who reaches `intake` can ask for a fetch.

## Decision

This replaces in ADR-0006 how often keys are fetched, and adds to what
ADR-0026 says of `/readyz`.

- `intake` fetches the keys of all its issuers when it starts, and tries again
  until it has had those of each once. After that a fetch follows only from a
  token that names an unknown key.
- One fetch runs at a time for each issuer. The next waits 30 seconds after
  one that succeeded, and 1, 2, 4, then 5 seconds after failures in a row,
  whoever asks for it. The wait counts from the end of a fetch, so the tokens
  that waited for one that failed share its failure. An answer that holds no
  key counts as a failure, and the keys held before it stay.
- `/readyz` of `intake` answers 503 until the schema is up to date and the keys
  of every issuer were fetched once, or 30 seconds have passed since it began
  to fetch them. Then it answers 200 until the process stops. An event that
  arrives earlier is handled as any other.
- The chart gives `intake`'s pods the resolver option `timeout:2`.
- The login of `web` has the same waits. `web` fetches nothing at start.

## Alternatives

- **Ready only with the keys of every issuer:** a wrong address would stop a
  rollout, but while one issuer is away, pods that restart would serve the
  senders of no other issuer either.
- **Ready without waiting for keys:** the first events after each rollout can
  still be refused.
- **A shorter wait alone:** the first event still pays for a fetch that fails.
- **More time for a fetch:** a lost packet is survived, and events wait for
  longer than 5 seconds, which some senders do not.
- **Fetching the keys on a schedule:** finds a new key sooner, at the cost of
  requests that nothing asked for.

## Consequences

- A rollout can end while one issuer cannot be reached. Its senders get 503,
  and intake's log names it.
- Tokens with made-up key names cause at most one fetch per wait: one every 30
  seconds while the issuer answers, one every 5 while it does not.
- An issuer that is away gets a request at most every 5 seconds from each pod
  that never had its keys.
- When all pods start at once, senders are refused a connection for up to 30
  seconds longer if an issuer is away.
- Outside the chart, the resolver's options are for whoever runs `intake` to
  set.
