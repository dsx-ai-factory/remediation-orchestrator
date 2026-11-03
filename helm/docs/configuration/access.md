# Authentication and access

Use this page to choose how users reach and sign in to NRO, and to configure the proxy
and Teleport modes. For the default setup, Dex with an Ingress, follow the
[Shared K8s quick start](../quick-start/shared-k8s.md#dex-sign-in).

## Choose an authentication mode

Set `auth.mode` in your state file to match how users reach NRO, usually through an
identity service or proxy you already operate. This stack does not install Dex or the
proxy/Teleport infrastructure. The default is `dex`; Dex is an OpenID Connect identity
provider that NRO uses for sign-in.

| Users reach NRO through | `auth.mode` |
| --- | --- |
| NRO's own sign-in, backed by an existing Dex | `dex`, the default |
| A proxy that authenticates them and forwards a standard bearer token, such as an Envoy Gateway `SecurityPolicy` or oauth2-proxy | `oidcProxy` |
| nvproxy, which forwards their token in the `X-Nvproxy-Auth-Token` header or the `nvproxyIdToken` cookie | `nvproxy` |
| Teleport application access | `teleport` |
| Nothing, on an isolated local cluster with `-e local` | `developmentNone`, the `local` default |

Authentication establishes who a user is. Authorization controls what that user can do
in NRO; `auth.siteAdminGroups` identifies the groups granted site-administrator access.

Every mode except `developmentNone` also needs administrator groups in
`auth.siteAdminGroups` or an explicit opt-in
([Authorization](../../charts/remediation-orchestrator/README.md#authorization)). The
[chart's mode table](../../charts/remediation-orchestrator/README.md#authentication-modes)
says who verifies the identity in each mode and what each one requires.
For `dex`, follow the [Dex sign-in](../quick-start/shared-k8s.md#dex-sign-in) step of the
Shared K8s quick start. To accept verified NVProxy tokens alongside Dex, set
`auth.trustedJwtIssuers` at the top level of your state file as described in the
[chart's Dex configuration](../../charts/remediation-orchestrator/README.md#dex).
For the other modes, use the next section.

## Authenticate through a proxy or Teleport

NRO can trust an identity layer in front of it instead of using Dex. Set `auth.mode` to
`oidcProxy` or `nvproxy` for an authenticating proxy, or to `teleport` for Teleport
application access ([choose a mode](#choose-an-authentication-mode)). Untrusted clients
must reach NRO only through the identity layer, so set the following keys. Place the
`remediation-orchestrator.*` keys under the passthrough:

| Key | Value |
| --- | --- |
| `auth.siteAdminGroups` | At least one group, unless an opt-in below applies |
| `auth.dex` | Leave empty; drop the `dex:` block from your state file |
| `remediation-orchestrator.networkPolicy` | `enabled: true` with `ingressPeers` that select only the proxy or Teleport agent pods |
| `remediation-orchestrator.ingress.enabled` | `false` |
| `remediation-orchestrator.service.type` | `ClusterIP`, the default; a NodePort or LoadBalancer Service would bypass the proxy |
| `remediation-orchestrator.httpRoute.enabled` | `false` in nvproxy and teleport; in oidcProxy it may carry the proxy's route |

Each `ingressPeers` entry must select pods or namespaces by label, or be a narrow
`ipBlock`. The [proxy-mode reference](../../charts/remediation-orchestrator/README.md#the-proxy-modes)
lists the accepted shapes. The cluster must enforce NetworkPolicy. A namespace-only
selector admits every pod in that namespace; use it only when all those pods are trusted.
`helm test` connects directly to NRO and needs its own peer, for example
`podSelector: {matchLabels: {app.kubernetes.io/component: test}}`. That peer also
bypasses the identity layer, so restrict who can create or label matching pods.

In a proxy mode, skip the Dex client Secret when you create the namespace and Secrets.
For Teleport, replace your state file's `auth:` block with the one below. Merge the shown
settings into your existing `remediation-orchestrator:` block, or add that block if it is
absent. Keep its other settings:

```yaml
auth:
  mode: teleport
  siteAdminGroups:
    - remediation-orchestrator-admins
  teleport:
    appName: remediation-orchestrator
    issuer: teleport.example.org

remediation-orchestrator:
  networkPolicy:
    enabled: true
    ingressPeers:
      - namespaceSelector:
          matchLabels:
            kubernetes.io/metadata.name: teleport-agent
  ingress:
    enabled: false
```

The [Teleport reference](../../charts/remediation-orchestrator/README.md#teleport) lists
the optional Teleport settings. For nvproxy or oidcProxy, set `auth.mode` to that mode,
remove the `teleport` block, list the issuers whose tokens the proxy forwards in
`auth.trustedJwtIssuers` ([trusted JWT issuers](../../charts/remediation-orchestrator/README.md#trusted-jwt-issuers))
and select the proxy's pods in `ingressPeers`. The proxy must
authenticate every request and set or strip every credential that NRO reads in that mode
([proxy credential requirements](../../charts/remediation-orchestrator/README.md#oidcproxy)).
The chart cannot check the proxy's policy.

To keep `rbac` authorization but allow no administrators, set
`auth.allowEmptySiteAdminGroups: true`. To turn off authorization, set
`auth.authorizationProvider: none` and leave `auth.siteAdminGroups` empty. These are
different choices; both print a warning at install. See
[Authorization](../../charts/remediation-orchestrator/README.md#authorization).

## Next steps

- Apply the change: render, deploy and verify as in
  [Render, deploy and verify](../quick-start/shared-k8s.md#5-render-deploy-and-verify),
  signing in through your proxy or Teleport.
- Look up the other state keys: [State keys](environments.md#state-keys).
- Sign-in fails: [Bootstrap, application and login](../operations/troubleshooting.md#bootstrap-application-and-login).
