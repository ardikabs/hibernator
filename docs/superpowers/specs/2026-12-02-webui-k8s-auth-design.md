# Web UI: Kubernetes-delegated BFF to API trust

Status: implemented (hib-fj0), revised 2026-12-02 (hib-1ju). Revises D6 of `2026-11-29-webui-value-features-design.md`.

## Problem

D6 had `hibernator-ui` sign a session JWT that `hibernator-api` verified with a shared key.
That left two components sharing an HMAC secret (or a key pair), an algorithm, an issuer and an
audience, all of which an operator had to create, keep in step and rotate. Hibernator only runs
on Kubernetes, which already provides workload identity, so the shared secret is avoidable.

D6 also described the design as "Argo CD style". That is inaccurate for SSO. Argo CD stores the
identity provider's (or Dex's) ID token in its cookie and verifies it against the issuer's JWKS;
it signs its own tokens only for local users and API tokens. What `hibernator-ui` does is closer
to a small Dex: it turns GitHub/GitLab OAuth2 (no ID token, group membership fetched from
separate APIs) into a token the API understands.

## Decision

1. **BFF to API trust is Kubernetes workload identity.** The UI pod runs as its own
   ServiceAccount and mounts a projected token (audience `hibernator-api`, short expiry, rotated by
   the kubelet). Every API call carries it as the bearer token. The API validates it with a
   TokenReview. No key, algorithm, issuer or audience is shared between the two components.
2. **Who is the user?** When the validated caller is the configured *trusted UI ServiceAccount*,
   the API takes the end-user identity from `X-Hibernator-User`, `X-Hibernator-Email` and
   `X-Hibernator-Groups`. When the caller is any other ServiceAccount, the principal is that
   ServiceAccount: subject `sa:<namespace>/<name>`, group `sa-ns:<namespace>`. This also serves
   `kubectl create token <sa> --audience hibernator-api` for direct logins and CI, which answers
   Q-B6 (non-UI machine clients) of the original spec.
   Identity headers from any caller other than the trusted ServiceAccount are ignored.
3. **Casbin is unchanged.** It still receives a `Principal` and decides everything.
4. **The session cookie keeps a secret, but it is BFF-private** (`BFF_SESSION_SECRET`): it only
   protects the cookie from tampering and is not shared with the API.
5. **There is one mode.** The first version of this change kept the static-key verifier as
   `--api-auth-mode=jwt`. It was removed on 2026-12-02 (see Revision), so there is no mode flag.
   Startup fails when the trusted ServiceAccount is not configured.

## Consequences

- **Trust level is unchanged.** The API already trusted whoever held the signing key; now it
  trusts the trusted ServiceAccount to name the user. Restrict network access to the API
  (NetworkPolicy) so only the UI pods reach it.
- **Revocation is gone.** The API no longer sees a per-user token, so it has no `jti` to put on a
  deny list. Signing out clears the BFF cookie; a stolen cookie stays valid until its
  expiry (default 15 minutes). A server-side session store in Valkey is the follow-up if
  immediate revocation matters.
- **Each request needs a TokenReview**, mitigated by a short cache keyed by a hash of the token
  and bounded by the token's own expiry. A failed review is cached briefly; an API error talking
  to the Kubernetes API answers `503`, not `401`.
- **Direct ServiceAccount logins** become possible with no extra component, and the access policy
  matches them as `sa:<namespace>/<name>`.

## Not in scope

Impersonating users against the Kubernetes API (D7 stands: Casbin is authoritative), OIDC issuers
for end users, and server-side BFF sessions.

## Revision 2026-12-02 (hib-1ju): the `jwt` mode is removed

The Web UI had never been released, so nothing depended on the static-key mode, and keeping it
meant keeping a second authentication path (and its secrets, chart values and tests) that
nobody would use. It was removed rather than deprecated:

- **API:** `JWTVerifier`, `--api-auth-mode`, `--api-jwt-*`, `--api-revocation-fail-closed`, the
  `RevocationStore` (Noop, memory, Valkey), the middleware's revocation check, and
  `POST /api/v1/auth/revoke` (OpenAPI and generated code included). The `golang-jwt` dependency
  went with them. Valkey remains for the view cache and SSE pub/sub.
- **BFF:** `BFF_AUTH_MODE`, `BFF_JWT_*`, the asymmetric algorithms, the legacy
  `Bearer <cookie>` proxy branch and the sign-out revoke call. `BFF_SESSION_SECRET` signs the
  session cookie with HS256, and nothing else is configurable.
- **Chart and demo:** `apiServer.auth.mode`, `apiServer.jwt.*`, `ui.jwt.*`, their guards and CI
  value files, and `DEMO_AUTH_MODE`.

Local development uses the same path as a cluster: mint a token with
`kubectl create token <sa> --audience hibernator-api` and name that ServiceAccount with
`--api-trusted-sa-name`/`--api-trusted-sa-namespace` (`make demo-ui` does this on a throwaway
cluster). A Kubernetes ServiceAccount token is itself a JWT, which is one more reason not to
accept a second kind of JWT on the same header.
