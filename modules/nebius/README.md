# Nebius module

<!-- module-catalog:start -->

> **Prerequisites and limitations** — [Module catalog](../../docs/docs/reference/module-catalog.md)
>
> **`nebius`: Documented setup.** Provider operations use an operator-owned Nebius account.
> Prerequisites: Supply API credentials and project and instance identifiers with the documented permissions.
>
> Setup guidance does not establish QA validation or production support.

<!-- module-catalog:end -->

This package provides Nebius compute instance lifecycle, maintenance-event,
and optional knowledge graph integrations.

## Configuration

```toml
[modules.nebius]
PrivateKey = "<PEM-encoded-service-account-private-key>"
PublicKeyId = "<public-key-id>"
ServiceAccountId = "<service-account-id>"
Domain = "<api-domain>:443"
TenantID = "<project-id>"
EnableKnowledgeGraphSync = false
```

- `PrivateKey`: PEM-encoded service account private key. When supplied through
  an environment variable, encode newlines as `\n`.
- `PublicKeyId`: ID of the public key matching `PrivateKey`.
- `ServiceAccountId`: Service account ID.
- `Domain`: Nebius API domain and port.
- `TenantID`: Nebius project ID.
- `HostnameLabel` (optional): Instance label mapped to the knowledge graph
  `hostname` property. It defaults to `bcm_hostname`.
- `KnowledgeGraphLabels` (optional): Instance labels emitted as knowledge graph
  properties. Labels with empty values are skipped. The defaults are
  `bcm_cluster`, `bcm_cluster_generation`, `bcm_hostname`, `bcm_node_class`,
  and `bcm_node_index`.
- `EnableKnowledgeGraphSync` (optional): Enables the periodic Temporal schedule
  that syncs instance state to the knowledge graph. It defaults to `false`.
- `Insecure` and `EndpointOverride` are legacy compatibility fields. They may
  be omitted or set to `false` and an empty string, respectively. Any value
  that disables TLS or redirects the endpoint is rejected.

The default `HostnameLabel` and `KnowledgeGraphLabels` use a BCM-oriented label
convention for compatibility with an existing deployment model. Deployments
using another label taxonomy should set both fields explicitly. Knowledge graph
sync remains disabled unless `EnableKnowledgeGraphSync` is set.

## Starlark API

The module exports `list_instances`, `get_instance_by_name`,
`get_instance_by_id`, `start_instance`, `stop_instance`, `reset_instance`,
`set_instance_unhealthy`, `wait_for_maintenance_event`, and
`on_maintenance_event`.

`MnInstance` exposes `id`, `parent_id`, `name`, `labels`, `state`,
`maintenance_event_id`, `created_at`, and `ip_addresses`.
