# Akamai provider module

The `akamai` module exposes Linode and LKE operations to breakfix scripts. Scripts own workload isolation, identity joins, repair policy, provider escalation, and validation before return to service.

```toml
[modules.akamai]
token = "{env:AKAMAI_API_TOKEN}"
# Optional: base_url = "https://api.linode.com/v4"
# Optional: request_timeout = "30s"
```

## Operations

| Function | Purpose |
| --- | --- |
| `list_instances(page=1, page_size=100)` | Read Linode inventory for a stack-owned registry collector. |
| `get_instance(instance_id)` | Read a Linode's state, host identifier, and LKE membership. |
| `reboot_instance(instance_id, config_id=None)` | Submit a VM reboot. |
| `stop_instance(instance_id)` / `start_instance(instance_id, config_id=None)` | Shut down or start a VM. |
| `wait_for_instance_state(instance_id, state, timeout="10m", poll_interval="15s")` | Wait for provider state `running` or `offline`. |
| `list_lke_node_pools(cluster_id, page=1, page_size=100)` | Read pools and their worker-to-Linode mappings. |
| `get_lke_node(cluster_id, node_id)` | Read a worker's current mapping. |
| `resolve_lke_node(instance_id, cluster_id=None)` | Resolve a Linode to one current LKE worker. |
| `recycle_lke_node(cluster_id, node_id, expected_instance_id)` | Recheck the mapping and submit one worker recycle. |
| `create_support_ticket(summary, description, instance_id=None, lke_cluster_id=None, severity=None)` | Open a case for exactly one Linode or LKE cluster. Severity may be 1–4. |
| `attach_support_ticket_file(ticket_id, file)` | Attach an NRO file reference to an open case. |
| `get_support_ticket(ticket_id)` | Read a known case. Severity is nullable text; numeric provider values are returned as decimal strings. |
| `wait_for_support_ticket_closed(ticket_id, timeout="168h", poll_interval="5m")` | Wait for the case to close; returns ID and status only. |

A page contains `items`, `page`, `pages`, `results`, `issues`, and `complete`. A malformed row is reported in `issues`; a registry collector must reject incomplete snapshots and verify pagination before using them to remove nodes. Provider pages or activity results over the 8 MiB and 1 MiB limits respectively fail explicitly, even if the page size is reduced to the provider minimum.

## Safety and retries

Linode instance IDs and LKE cluster IDs are positive integers; LKE worker IDs are opaque strings. A script supplies the instance ID from its stack and confirms the join before provider actions. Recycling deletes local storage. The preflight check is not atomic, so the caller must serialize repair ownership. LKE does not provide a direct old-worker-to-replacement mapping.

A successful power or recycle call acknowledges submission, not completion. `running`, Kubernetes Ready, and ticket `closed` do not by themselves prove a successful reboot, hardware repair, GPU health, or safe return to service.

Temporal retries provider reads using the shared fast activity budget and retry policy, honoring `Retry-After`. The LKE resolver has no additional overall deadline; callers can bound the enclosing workflow. State waits use retrying activities with the requested polling interval. Writes are single-attempt: on `RateLimited`, wait for the reported delay before deliberately retrying; after `SubmissionUnknown` or `AcceptedUnresolved`, reconcile before any retry. An uncertain ticket create currently requires operator reconciliation in the provider console; this module does not list cases. An uncertain attachment upload also requires reconciliation before retrying.

Identity mismatch errors report available resource IDs. Provider response bodies and transport details are omitted from errors. The pinned schema describes ticket severity as 1–3 on creation and text on reads; newer published documentation describes numeric severity 1–4. Confirm the live contract before relying on severity. API reference: [Linode OpenAPI schema 4.229.1](https://github.com/linode/linode-api-openapi/blob/0d4115515880ddf2836dd26ec2de267df162f4a4/openapi.json).

Akamai documents attachment support for image files, PDF, and `.txt`; `.zip` and `.tar.gz` are not in the published accepted extensions. Confirm supported formats and file-size limits with Akamai. Uploads use the shared slow activity timeout (5 minutes per attempt, 3 hours including queueing) rather than `request_timeout`; they do not retry automatically.

## Capacity reads

Configure the optional capacity credential separately from the Linode API token:

```toml
[modules.akamai]
token = "{env:AKAMAI_API_TOKEN}"
capacity_token = "{env:AKAMAI_CAPACITY_TOKEN}"
# Defaults shown; override only for another trusted API endpoint.
capacity_base_url = "https://extapi.linode.com"
request_timeout = "30s"
```

A mounted JSON secret can instead supply `capacity_token`, for example
`"{jsonfile:/etc/secrets/akamai-capacity:token}"`. The deployment must synchronize
and mount that file; adding a value to a secret store alone does not configure the
module. Credentials stay in module configuration and are not workflow arguments.
The existing Linode token is still required; capacity calls fail with
`NotConfigured` when the separate capacity token is absent.

```python
page = akamai.list_capacity_hosts(region="us-east")
hosts = page.items
# Fetch additional pages explicitly when page.pages > page.page.
```

Only request page 2 when `page.pages > 1`. Each call performs one read of
`GET /capacity?region=...&page=...`; it does not scan other regions, start a
poller, or request maintenance. The response exposes `items`, `page`, and
`pages`. Host records include `uuid`, `region`, `health_change_dt`, `gpu_count`,
`is_healthy`, `is_spare`, `in_use`, `sku`, nullable `linode_id`, and `vpc`
placements (`vpc_id`, `label`, `subnet_id`, `type`). Null VPC lists become empty
lists. The parser accepts the API's `data` envelope, numeric pagination, and
boolean health fields. Missing health flags, malformed rows, region mismatches,
and duplicate UUIDs within a page fail the entire call.

`akamai.get_capacity_host(uuid)` reads `/capacity/{uuid}` and returns one host,
requiring its UUID to match the request. The endpoint returns a host object
directly, with the same field types as list entries. HTTP 404 produces
`NotFound`; malformed objects and mismatched identities fail. List and UUID
response shapes were checked against the live API; tests use synthetic host
records with those shapes.

Both calls accept an optional `params` dictionary of additional, non-secret
query parameters. Values must be strings and are URL-encoded. For example:

```python
host = akamai.get_capacity_host(uuid="host-uuid")
# Use filters only after the provider documents support for them.
page = akamai.list_capacity_hosts(region="us-east", params={"sku": "example-sku"})
```

`params` cannot override the list call's explicit `region` or `page`. Extra
parameters are passed through; the provider determines whether they are
supported and may ignore unknown names. Do not use them as an ownership guard.
They are recorded in workflow history, so credentials belong in module
configuration, never in `params`.

The API can return cached observations. `health_change_dt` is preserved as a
provider timestamp, without assuming it is incident onset or the observation's
freshness. An unhealthy, non-spare host is a candidate for workflow evaluation;
the workflow must establish current cluster membership and serialize against an
existing repair before acting. `uuid` matches the instance's `host_uuid` and
`linode_id` can be null for an unassigned host. Pagination is not an atomic
snapshot: callers must check for page-count changes and repeated host identities
across pages. This API reuses the module's read retry policy, request timeout,
and JSON/activity-result limits.
