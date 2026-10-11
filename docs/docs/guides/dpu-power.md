---
title: Guarded DPU restart
---

`nico.dpu_power()` submits a `GracefulRestart` for one DPU through NICo
Core's existing `AdminPowerControl` gRPC operation. It does not invoke
reprovisioning or request firmware installation. No new NICo REST endpoint
is required.

```python
result = nico.dpu_power(
    "hall",
    "host-id",
    "dpu-id",
    site_id="site-uuid",
)
```

The selected data hall must have an admin gRPC connection, its mTLS trust
configuration, and `site_id` configured. The connection may be direct or
relayed through the Agent. `enable_dpu_remediation` defaults to `false` and
must be explicitly enabled for this operation. The optional call argument
`site_id` must match the configured site; omitting it uses that site.

Immediately before dispatch, Remediation Orchestrator reads the host and DPU from that same
connection, checks their types and association, and queries the host's
attached instances. Missing or conflicting identities, attached instances,
failed reads, and an unknown site prevent dispatch. There is no
attached-instance acknowledgement override for this binding because the
existing RPC cannot condition dispatch on the current tenant identity.

The operation is deliberately limited to `GracefulRestart`. The caller
cannot select a host power cycle, force reset, or reprovisioning fallback.
An accepted result contains `accepted`, `cluster`, `dpu_machine_id`,
`site_id`, and `action`. Acceptance does not prove recovery. Observe the
DPU's state and health before reporting remediation success.

The activity uses one attempt. A timeout or transport failure after dispatch
is ambiguous: the DPU might already be restarting. Observe the target and
escalate rather than submitting another power action. Temporal cancellation
does not undo a power action that NICo has dispatched. This RPC has no
operation ID, idempotency key, or asynchronous cancellation API.

Outcome metrics are recorded in `maestro_nico_dpu_power_requests_total`:
`accepted`, `rejected`, `preflight_failure`, and `ambiguous_failure`.
Dispatch logs include the data hall, configured site, DPU ID, and outcome.

This binding alone is not an automatic remediation workflow. The workflow
must own the per-host claim, allocation exclusion, eligibility check,
incident deduplication, and cooldown. Preflight reads and power dispatch are
not atomic; preserve allocation exclusion throughout the action. Keep the
remediation switch off for unattended use until those policies and a live
site compatibility test have been validated.

For owner-bound monitoring, bounded read retries, stable health validation, and
verified durable-claim completion, see [DPU recovery validation](dpu-recovery.md).
The recovery monitor requires REST as well as admin gRPC, an explicit approved
site contract, and preserved NICo allocation exclusion.
