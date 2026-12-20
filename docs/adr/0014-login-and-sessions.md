# ADR-0014: Login through OpenID Connect, sessions in memory

- Status: accepted
- Date: 2026-12-20
- Deciders: aimd54

## Context

`web` shows every team's names to whoever reaches it, so it listens on
loopback by default. Serving several teams needs to know who is viewing
and which groups they are in, without adding a secret to keep where the
platform can avoid one.

Keycloak's recorded answers (`internal/fixtures/identity`) show that a
client can authenticate with a Kubernetes ServiceAccount token alone,
that a refresh returns an ID token with the groups of the moment, that a
second login from the same browser shows no page while the provider's
session lasts, and that a refresh is refused once that session is ended.

## Decision

- A `login` section in the configuration turns login on. Without it,
  `web` behaves as before, and `saravus demo` never has one.
- `web` uses the authorization code flow with PKCE, `state` and `nonce`.
  It authenticates with a token file sent as a client assertion, or with
  a client secret file for providers that accept no assertion.
- The ID token is checked as senders' tokens are (ADR-0006): signature,
  issuer, audience, times, RS256 and ES256 only; and, at login, its
  nonce.
- A login in progress is kept in a short-lived cookie sealed under a key
  made at start, not in the server's memory.
- The browser holds a random session ID in an HttpOnly, Secure,
  `SameSite=Lax` cookie. Tokens and groups stay in the memory of `web`,
  which runs as one replica.
- Without a session, a page redirects to the provider and an API request
  gets 401. A failed callback shows a page and never redirects.
- A session in use refreshes before its access token expires and takes
  its groups from the new ID token. A refused refresh ends it. While the
  provider cannot be reached, the last known groups hold for 15 minutes
  after the access token expires, then requests get 503. A session lasts
  at most 12 hours by default.
- A person's teams come from their groups through `ownership.people`.
  Configured groups name the admins. Anyone the provider authenticates
  may log in; with no team they see an empty home page that says why.
- Logging out ends the provider's session too, where it offers that.

## Alternatives

- Sessions in Postgres: they survive a restart and allow several
  replicas, but whoever holds the database and its key can act as every
  person.
- Tokens in the browser: nothing to keep on the server, and any script
  that runs in the page can take them.
- A proxy that logs people in before `web`: no login code here, but
  `web` would trust a header, and would lack the token it needs to read
  other services as the person.
- Client assertions only: one path and no secret, which shuts out
  providers that do not accept a platform's tokens.

## Consequences

- A restart logs everyone out. Browsers log in again without a prompt
  while the provider's session lasts.
- Leaving a group takes effect at the next refresh: five minutes with
  Keycloak's default, up to 20 while the provider is down. A provider
  that returns no ID token on refresh delays it to the next login.
- `web` cannot run as several replicas.
