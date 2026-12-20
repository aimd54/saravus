# Recorded logins, exchanges and refreshes

What Keycloak 26.8.3, with no feature flag, answered to a client that
authenticates with a Kubernetes ServiceAccount token, exchanges a
person's token for one per audience and refreshes their session. `make characterize-identity` makes
them; edit nothing here by hand.

- `http/`: one request per file, with what was asked, the status, and the
  error or the claims of the tokens granted, the ID token's under
  `idClaims`. Tokens are not kept.
- `manifest.json`: the pins they were made with and each file's SHA-256.

## The setup

The realm is `hack/characterize/identity/realm.json`. Its `kubernetes`
identity provider names the cluster's ServiceAccount issuer. The client
`saravus` has no secret: its authenticator is `federated-jwt`, bound to
one ServiceAccount, and `standard.token.exchange.enabled` is on. Two
optional client scopes, `metrics` and `catalog`, each add the audience of
the same name; `metrics` adds `vm_access`, read from an attribute of the
person's groups. A third audience, `reports`, exists, and its scope is not
given to the client. Alice, in `team-sales`, logs in through the
authorization code flow. The ServiceAccount tokens come from the API
server's TokenRequest, valid for one hour. The last five cases run in
the order listed, after the exchanges; Keycloak's admin API moves Alice
to `team-ops` and then logs them out.

## The answers

| File | Asked | Answer |
|---|---|---|
| `login` | Alice's code, redeemed with the ServiceAccount token | 200, with a refresh token; the access token has no `aud` |
| `login-other-client` | The same, as the client `other` | 200 |
| `metrics` | Audience and scope `metrics` | 200: `aud` is `metrics`, with `groups` and `vm_access` |
| `catalog` | Audience and scope `catalog` | 200: `aud` is `catalog`, with `groups` and no `vm_access` |
| `both-scopes-one-audience` | Audience `metrics`, both scopes | 200: `aud` is `metrics` alone; `scope` names both |
| `scope-without-audience` | Scope `metrics`, no audience | 200: the same claims as `metrics` |
| `audience-without-scope` | Audience `metrics`, no scope | 400 `invalid_request`: the audience is not available |
| `audience-not-allowed` | Audience `reports`, no scope | 400 `invalid_request`: the audience is not available |
| `audience-and-scope-not-allowed` | Audience and scope `reports` | 400 `invalid_scope` |
| `audience-unknown` | An audience that is no client | 400 `invalid_client`: audience not found |
| `assertion-for-another-audience` | `metrics`, with the right ServiceAccount's token for another audience | 400 `invalid_client`: invalid token audience |
| `assertion-of-another-account` | `metrics`, with another ServiceAccount's token | 400 `invalid_client` |
| `no-assertion` | `metrics`, with no client assertion | 401 `invalid_client` |
| `client-without-exchange` | `metrics`, as `other`, whose exchange switch is off | 400 `invalid_request` |
| `subject-of-another-client` | `metrics`, with Alice's token issued to `other` | 403 `access_denied` |
| `login-again` | A second login from the same browser | 200, with no page shown: the redirect carries a code at once |
| `refresh` | Alice's refresh token | 200, with a new access, ID and refresh token; the ID token has no `nonce` |
| `refresh-after-group-change` | The same, once Alice has moved to `team-ops` | 200: both tokens name `/team-ops` alone |
| `refresh-after-logout` | The same, once an administrator has logged Alice out | 400 `invalid_grant`: session not active |
| `exchange-after-logout` | `metrics`, with Alice's unexpired access token, after the same logout | 400 `invalid_request`: invalid token |

A request must name the scope that carries the audience: the audience
alone is refused with the same answer as one the client may not have.
Exchanged tokens last five minutes, the realm's default, and come without
a refresh token. One ServiceAccount token served every request of the
run, so Keycloak accepts it more than once.
