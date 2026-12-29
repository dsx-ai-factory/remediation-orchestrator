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
| `list_support_tickets(page=1, page_size=100)` | Read one page of cases, open cases first. Use it to reconcile an uncertain ticket create. |
| `get_support_ticket(ticket_id)` | Read a known case. Severity is nullable text; numeric provider values are returned as decimal strings. |
| `wait_for_support_ticket_closed(ticket_id, timeout="168h", poll_interval="5m")` | Wait for the case to close; returns ID and status only. |

A page contains `items`, `page`, `pages`, `results`, `issues`, and `complete`. A malformed row is reported in `issues`; a registry collector must reject incomplete snapshots and verify pagination before using them to remove nodes. Provider pages or activity results over the 8 MiB and 1 MiB limits respectively fail explicitly, even if the page size is reduced to the provider minimum.

## Safety and retries

Linode instance IDs and LKE cluster IDs are positive integers; LKE worker IDs are opaque strings. A script supplies the instance ID from its stack and confirms the join before provider actions. Recycling deletes local storage. The preflight check is not atomic, so the caller must serialize repair ownership. LKE does not provide a direct old-worker-to-replacement mapping.

A successful power or recycle call acknowledges submission, not completion. `running`, Kubernetes Ready, and ticket `closed` do not by themselves prove a successful reboot, hardware repair, GPU health, or safe return to service.

Temporal retries provider reads using the shared fast activity budget and retry policy, honoring `Retry-After`. The LKE resolver has no additional overall deadline; callers can bound the enclosing workflow. State waits use retrying activities with the requested polling interval. Writes are single-attempt: on `RateLimited`, wait for the reported delay before deliberately retrying; after `SubmissionUnknown` or `AcceptedUnresolved`, reconcile before any retry. After an uncertain ticket create, call `list_support_tickets` and match on summary, entity, and opened time before any retry. Read every page and inspect the `issues` of each page first: a rejected row can hide the case, and a match can be on a later page. `complete` shows only that the rows of one page decoded. It does not show that the search covered all tickets. The call is unfiltered; the provider documents `status`, `opened`, and other filterable fields, but this module does not send filters. An uncertain attachment upload also requires reconciliation before retrying.

Identity mismatch errors report available resource IDs. Provider response bodies and transport details are omitted from errors. The pinned schema describes ticket severity as 1–3 on creation and text on reads; newer published documentation describes numeric severity 1–4. Confirm the live contract before relying on severity. API reference: [Linode OpenAPI schema 4.229.1](https://github.com/linode/linode-api-openapi/blob/0d4115515880ddf2836dd26ec2de267df162f4a4/openapi.json).

Akamai documents attachment support for image files, PDF, and `.txt`; `.zip` and `.tar.gz` are not in the published accepted extensions. Confirm supported formats and file-size limits with Akamai. Uploads use the shared slow activity timeout (5 minutes per attempt, 3 hours including queueing) rather than `request_timeout`; they do not retry automatically.
