# ADR-0016: Live state is read as the person viewing

- Status: accepted
- Date: 2026-12-20
- Deciders: aimd54

## Context

ADR-0013 reads metrics and the catalog with one token for every viewer,
because `web` had no login. With a login (ADR-0014), an answer to that
token would show people what `web` may read, and it could not serve as
the proof of access that ADR-0015 asks for.

Keycloak's recorded answers (`internal/fixtures/identity`) show that a
person's access token can be exchanged for one per audience when the
request names both the audience and the scope that carries it. The
exchanged token lasts five minutes and comes without a refresh token.

## Decision

This replaces, when login is on, two points of ADR-0013: the one token
for every viewer, and answers shared by every view.

- The `metrics` and `catalog` sections each name an audience and a scope.
  `web` exchanges the person's access token for one per audience, keeps
  it in the session and exchanges again shortly before it expires.
- An answer is kept for `--refresh` and shared only between the views of
  the same person, told apart by issuer and subject.
- A refused exchange, a 401, a 403 or a timeout leaves the hop `unknown`
  with the reason.
- A `tokenFile` beside `login` is refused at start. An API with no
  audience configured is not asked.
- Without login, ADR-0013 holds unchanged.

## Alternatives

- The shared token as a fallback for providers without token exchange:
  live state in more places, but an answer would say nothing about what
  the viewer may read.
- The person's login token sent as it is: no exchange, and each service
  would receive a token that the others accept.
- One login client per audience: no exchange either, at the price of a
  login per service.

## Consequences

- Live state needs a provider that exchanges tokens. Login does not.
- Load on the metrics API and the catalog grows with the number of
  people viewing: each question at most once per `--refresh` per person,
  and only about hops that person sees.
- What a person sees of live state follows the rules those services
  already apply to them.
