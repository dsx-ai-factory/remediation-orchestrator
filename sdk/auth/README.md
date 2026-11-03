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

Teleport authentication is opt-in. Remediation Orchestrator verifies each `Teleport-Jwt-Assertion` signature with the Teleport JWKS. It allows RS256 and ES256 signatures and verifies the issuer, audience, expiration, not-before time, and subject. The verifier caches JWKS reads and refreshes when Teleport rotates its signing key.

Configure the application with these environment variables:

```text
MAESTRO_ENABLE_TELEPORT_AUTH=true
MAESTRO_TELEPORT_ISSUER=teleport.example.com
MAESTRO_TELEPORT_AUDIENCE=http://nginx-service.maestro.example.svc.cluster.local:80
```

`MAESTRO_TELEPORT_JWKS_URL` is optional. Its default is `https://<issuer>/.well-known/jwks.json`.

After successful validation, Remediation Orchestrator uses `sub` as the user email and extracts groups from `traits.groups` as before.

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
| `rbac` | Scope constants and role-based helpers |

## Temporal Web authorization endpoint

Remediation Orchestrator exposes `GET /internal/authz/temporal` for an NGINX `auth_request`
subrequest. Temporal Web is shared across the deployment, so the endpoint
requires membership in a configured deployment-wide Site Admin OIDC group.
Tenant-local roles do not grant access.

The response has an empty body:

| Status | Meaning |
|--------|---------|
| `204` | The request is authenticated and has `site:admin`. |
| `401` | Authentication claims are missing. |
| `403` | The caller lacks `site:admin`, or Remediation Orchestrator authorization is disabled or invalid. |

The deployment merge request must configure an internal NGINX location for
this path, forward the original authentication cookie or authorization header,
and use it as the `auth_request` target for `/temporal/`.
This change does not add the NGINX configuration.
