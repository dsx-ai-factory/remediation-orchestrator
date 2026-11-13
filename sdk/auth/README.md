# sdk/auth

Auth system for Remediation Orchestrator. Supports browser sessions (OIDC via Dex), bearer tokens, validated Teleport application assertions, NVProxy forwarding, and OIDC bearer tokens, each verified against its issuer.

## OIDC authentication

`MAESTRO_ENABLE_OIDC_AUTH=true` accepts `Authorization: Bearer` tokens.
`MAESTRO_DISABLE_NVPROXY_AUTH=false` accepts the `X-Nvproxy-Auth-Token` header
and the `nvproxyIdToken` cookie. Both verify every token against
`MAESTRO_TRUSTED_JWT_ISSUERS`, a JSON array with one entry per trusted issuer:

```text
MAESTRO_TRUSTED_JWT_ISSUERS=[{"issuer":"https://idp.example.org","audience":"maestro","jwksUrl":"https://idp.example.org/keys"}]
```

A token passes when the entry for its issuer verifies its RS256 or ES256
signature with the entry's JWKS, its issuer, its audience, its expiration and its not-before time.
Remediation Orchestrator refuses to start when either provider is enabled
without an entry. A JWKS URL must use HTTPS, or plain HTTP to a loopback host
or an in-cluster service (`*.svc` or `*.svc.cluster.local`).

Clients can supply NVProxy header or cookie tokens directly. Trust issuers and
audiences for intended callers, and use built-in RBAC to limit their access.
With authorization set to `none`, every authenticated caller has full access.
If a proxy enforces additional access rules, block paths that bypass it; token
verification does not enforce those rules. OIDC bearer authentication requires
a validating proxy as the sole ingress. Dex validation remains earlier in the
provider chain, so valid Dex bearer tokens continue to use the Dex provider.

## Teleport authentication

Teleport authentication is opt-in. Use it when users reach Remediation Orchestrator
through Teleport application access. Remediation Orchestrator verifies each
`Teleport-Jwt-Assertion` signature with the Teleport JWKS. It allows RS256 and
ES256 signatures and verifies the issuer, audience, expiration and not-before
time. It rejects an empty subject. The verifier caches JWKS reads and refreshes
when Teleport rotates its signing key.

Configure the application with these environment variables:

```text
MAESTRO_ENABLE_TELEPORT_AUTH=true
MAESTRO_TELEPORT_ISSUER=teleport.example.org
MAESTRO_TELEPORT_AUDIENCE=http://remediation-orchestrator.nro.svc.cluster.local:6787
```

`MAESTRO_TELEPORT_ISSUER` is the Teleport cluster name, which must equal the JWT
`iss` claim exactly, without scheme or port. `MAESTRO_TELEPORT_AUDIENCE` is the URI
of the Teleport application that fronts the service. The JWT `aud` claim must
contain it. Remediation Orchestrator refuses to start when either value is blank.
The Helm chart sets these variables from `auth.teleport.*`. Refer to
the chart's [`auth.teleport` values](../../helm/charts/remediation-orchestrator/README.md#teleport).

`MAESTRO_TELEPORT_JWKS_URL` is optional. Its default is
`https://<issuer>/.well-known/jwks.json`. Set it when the Teleport proxy does not
serve its keys at that address. It must use HTTPS, or plain HTTP to `localhost`,
`127.0.0.1`, `[::1]` or an in-cluster service (`*.svc` or `*.svc.cluster.local`).

Run Remediation Orchestrator behind the Teleport agent as its only ingress. The
Helm chart requires a NetworkPolicy for this.

The Teleport provider runs after the Kubernetes ServiceAccount, session, Dex and OIDC
bearer providers and before NVProxy. It rejects an invalid `Teleport-Jwt-Assertion` and
stops the provider chain, so the request carries no identity and later providers are
not tried. Authorization then decides whether a request without an identity is denied.
With `rbac`, authorization denies it. With `none`, no scope check stops it, so only a
route's own identity check can refuse it.

After validation, Remediation Orchestrator maps the JWT claims. `sub` becomes the user's
identity and email, the first `traits.name` value becomes the display name,
`traits.groups` becomes the groups, and the `roles` claim becomes the role claims.
`MAESTRO_SITE_ADMIN_GROUPS` and `[[rbac.group_mappings]]` match the groups. The `roles`
claim carries Teleport role names, which `[[rbac.role_mappings]]` `claim_role` matches.

## Browser login flow

```mermaid
sequenceDiagram
    participant B as Browser
    participant M as Remediation Orchestrator
    participant D as Dex

    B->>M: GET /some/page
    M->>B: 302 /login?return_url=/some/page
    B->>M: GET /login
    M->>B: Login page (list providers)
    B->>M: POST /login (pick provider)
    M->>B: 302 -> Dex authorize
    B->>D: OIDC authorize
    D->>B: 302 -> /auth/callback
    B->>M: GET /auth/callback?code=...
    M->>D: Exchange code for token
    M->>M: Create session (SHA-256 hash of ID stored in DB, plain ID in cookie)
    M->>B: Set cookie + 302 -> /some/page
```

## Authenticated request flow

```mermaid
sequenceDiagram
    participant B as Browser
    participant MW as Middleware chain
    participant S as SessionProvider
    participant DB as Session DB

    B->>MW: Request + maestro_session cookie
    MW->>S: Authenticate(r)
    S->>S: SHA-256 hash cookie value
    S->>DB: Lookup(hashed ID)
    DB-->>S: Raw OIDC token
    S->>S: Validate JWT, extract Claims
    S-->>MW: *Claims
    MW->>MW: Inject claims into context
```

## Unauthenticated flow

```mermaid
flowchart TD
    A[Request with no credentials] --> B[Middleware: no claims]
    B --> C{RequireLogin}
    C -->|Accept: text/html| D[302 redirect to /login]
    C -->|API client| E[401 Unauthorized]
```

## Usage

```go
sys, err := auth.Setup(ctx, authCfg, sessionStore, mux, logger)
// ...
router.Use(sys.Middleware())            // run auth chain on every request
router.Use(sys.RequireLoginMiddleware()) // redirect unauthenticated browsers

claims := auth.ClaimsFromContext(r.Context())
```

## Package layout

| Package | Purpose |
|---------|---------|
| `token` | `Claims` type, `Authenticator` interface, OIDC token validation |
| `sdk/auth/session` | `Store` interface and Postgres implementation for server-side sessions |
| `sdk/auth/provider` | Auth provider chain: session, Dex OIDC, Teleport, and NVProxy providers |
| `sdk/auth/oidclogin` | Browser login/callback handlers and Dex reverse proxy |
| `sdk/auth/dex` | gRPC client for listing Dex connectors |
| `sdk/auth/authz` | Authorized mux, scope enforcement and the Temporal UI authorization endpoint |
| `rbac` | Scope constants and role-based helpers |

## Temporal UI authorization endpoint

Remediation Orchestrator exposes `GET /internal/authz/temporal` for an NGINX `auth_request`
subrequest. The Temporal UI is shared across the deployment, so the endpoint
requires membership in a configured deployment-wide Site Admin OIDC group.
Tenant-local roles do not grant access.

The response has an empty body:

| Status | Meaning |
|--------|---------|
| `204` | The request is authenticated and has `site:admin`. |
| `401` | Authentication claims are missing, or the authorizer finds no authenticated principal. |
| `403` | The caller lacks `site:admin`, or Remediation Orchestrator authorization is disabled or invalid. |

The Remediation Orchestrator Helm chart's Temporal UI proxy (`temporal.uiProxy.enabled`)
sends this `auth_request` subrequest for every `/temporal/` request and forwards the
caller's cookie and authorization headers. Refer to
[Temporal UI proxy](../../helm/charts/remediation-orchestrator/README.md#temporal-ui-proxy).
Another proxy in front of the Temporal UI must do the same.
