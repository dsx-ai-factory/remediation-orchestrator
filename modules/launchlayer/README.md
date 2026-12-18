# LaunchLayer

This optional module manages bare-metal VPCs, same-organization peerings, and
asynchronous compute requests through the LaunchLayer coordinator APIs. It reuses
the shared SSA token source and reads credentials inside activities. Construction
does not read the secret or contact a service.

```toml
[modules.launchlayer]
vpc_url = "https://platform.example.test/vpc"
compute_url = "https://platform.example.test/compute-api"
org_id = "maintenance"
user_id = "automation"
username = "automation"
ssa_token_url = "https://auth.example.test/token"
client_id = "{env:MAESTRO_SSA_CLIENT_ID}"
client_secret_path = "/etc/maestro/ssa/client_secret"
scope = "<scope-approved-by-the-service-owner>"
request_timeout = "30s"
```

Configure each URL as its service base URL, including the external gateway path
prefix. The client appends `/v1/...` without dropping that prefix. Only HTTPS is
accepted; redirects are rejected. Scope grants and LaunchLayer tenant access must
be provisioned separately. There is no onboarding form in this first version;
configuration is operator-managed TOML, until an onboarding form is added.

```python
network = launchlayer.ensure_tenant_operations_vpc(site_id="site-1")
network = launchlayer.wait_for_vpc(id=network.id)
peer = launchlayer.ensure_vpc_peering(vpc1_id=network.id, vpc2_id=service_vpc_id)
launchlayer.wait_for_vpc_peering(vpc1_id=network.id, vpc2_id=service_vpc_id)

request = launchlayer.create_instance(payload_json=json.encode({
    "instance_type": "bare-metal-small",
    "vpc_id": network.id,
    "fulfillment_strategy": "ALL_OR_NOTHING",
    "security_groups": {
        "primary_network_interface": [],
        "gpu_network_interface": [],
    },
    "provisioning": {"profile_ref": "repair-profile"},
}))
launchlayer.wait_for_request(id=request.id)
instances = json.decode(launchlayer.list_instances(vpc_id=network.id).body_json)
```

`create_instance` submits one capacity request and returns its **request ID**.
Use `get_request`, `list_requests`, and `list_instances` to identify the resulting
instance, then `get_instance` or `wait_for_instance` to observe it. Request
completion and instance readiness are separate states. The selected provisioning
profile and instance type must exist in the configured tenant.

## VPC ensure and readiness

The sequence follows the NICo module's ensure, validate, wait, and peer pattern.
`ensure_vpc(name=...)` looks up the organization's unique name before creating.
Lookup failures stop the operation. Concurrent create conflicts trigger another
lookup, and successful creates are fetched by their returned ID before use.
Organization, name, type, and lifecycle are validated; duplicate matches fail.
The current VPC list contract returns an unpaginated `vpcs` array.

`ensure_tenant_operations_vpc(site_id=...)` derives the stable name
`nro-operations-<first 32 hex characters of SHA-256(site_id)>` and uses the same
ensure operation. Repeated and concurrent calls with the same organization/site
key reuse the same VPC. Keep site keys stable and use their canonical spelling.
LaunchLayer assigns the VPC ID and VNI; it enforces name uniqueness within the
organization. Existing differently named VPCs are not automatically adopted.

The site key is a logical naming boundary. LaunchLayer VPCs span site shards;
the public VPC response has no top-level site ID. This helper does not assert
physical site membership or validate site-specific NICo mappings. Confirm those
through the supported shard/mapping API before site-local instance provisioning.

`wait_for_vpc(id=...)` polls aggregate status every 30 seconds using durable
Temporal timers and fails after 30 minutes without observable progress. A changed
status or nonempty changed `updated_at` resets the inactivity timer. When the
server omits `updated_at`, only status transitions count as progress. Continuing
progress can extend the total wait; use a workflow deadline to cap total duration.
Documented terminal failures and cancellation stop the wait. Call peering only
after VPC readiness; `ensure_vpc_peering` also rejects VPCs that are not ready.
Compute and peering waiters retain their bounded observation counts.

This VPC reuse/conflict reconciliation does not provide exactly-once compute
submission or takeover recovery.

## Retry and ownership boundary

The inspected Compute API assigns request IDs server-side and exposes no
idempotency key. Compute submission therefore uses one Temporal attempt. A lost
response or activity timeout can mean capacity was created: reconcile requests
and instances before explicitly submitting again. A workflow restart or an outer
workflow retry is also a new submission; this module does not promise exactly-once
compute creation. Live acceptance testing remains necessary after SSA access is
granted.

VPCs and peerings are restricted to the module's configured organization. Compute
ownership is injected from configuration, never supplied by a script. The API
gateway still owns authorization; this client does not forge identity headers.
Profile arguments and resource responses are recorded in workflow history: do not
put secrets in profile arguments.

## API gaps affecting Breakfix migration

The current VPC API supports peerings only between VPCs in the **same tenant**.
Cross-tenant peering requires an upstream API agreement.

The current Compute API has no instance takeover/reassignment endpoint. Maintenance
operations preserve the existing instance assignment and cannot substitute for
takeover. No speculative reassignment call is exposed here. Migration of the full
Breakfix workflow is blocked until LaunchLayer supplies that API contract and
safe compute submission reconciliation/idempotency requirements are resolved.

This module does not select VNIs, contact NICo directly, or delete platform-owned
VPCs. Site-local network mapping, prefixes, targeted repair-machine selection,
and assignment restoration must be agreed with LaunchLayer before using this
client for the complete remediation lifecycle.
