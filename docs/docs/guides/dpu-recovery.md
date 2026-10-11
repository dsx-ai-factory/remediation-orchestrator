---
title: DPU recovery validation
---

`nico.wait_for_dpu_recovery()` observes an already-submitted restart or firmware
reprovision. It never submits a power action, reprovision request, cancellation,
or rollback. An accepted action is not recovery.

## Prerequisites and contract

The observer needs both NICo REST and a site-bound admin gRPC connection,
`enable_dpu_remediation`, and an unassigned host held out of allocation with
`HostUpdateInProgress` classified `PreventAllocations`. The action owner must
establish and retain that protection. The observer checks protection and
host/DPU/site/Instance identity on every complete sample.

An operator-reviewed contract must supply exact Core host/DPU lifecycle states,
the DPU health-report source, successful probe IDs, terminal states if defined,
the recovery deadline, polling interval, stable health duration, and maximum
health age. There are no default lifecycle state names, health source, probe
names, or recovery timings. `contract_reference` records the contract being used;
it does not grant approval. Review invocation permissions and policy scripts
before allowing unattended use. Keep feature gates off until site contracts and
canaries are verified.

Assigned hosts are rejected. Their owning-tenant update path and completion
contract must be validated separately before automatic claim completion can be
allowed. Firmware observation currently compares one explicit component baseline
across all host DPUs; mixed component baselines or deployment-based validation
require operator handling.

## Build the policy

Use values from the approved contract rather than copying illustrative states
from another site:

```python
policy = nico.dpu_recovery_policy(
    contract_reference=contract["reference"],
    host_ready_states=contract["host_ready_states"],
    dpu_ready_states=contract["dpu_ready_states"],
    health_source=contract["health_source"],
    required_probes=contract["required_probes"],
    timeout=contract["timeout"],
    poll_interval=contract["poll_interval"],
    stable_for=contract["stable_for"],
    max_health_age=contract["max_health_age"],
    dpu_down_states=contract["dpu_down_states"],
    terminal_states=contract.get("terminal_states", []),
    max_read_failures=3,
)
```

The timeout is positive and at most 24 hours. The polling interval is at least
one second. Both the stable duration and maximum health age must be at least the
polling interval; the stable duration must be shorter than the deadline.
`max_read_failures` is a consecutive failure budget between 1 and 10.

## Observe and complete in the action-owner workflow

Acquire the durable claim before submitting the approved action. All restart and
firmware callers must share `nico-host/<host-machine-id>` and the same canonical
`data-hall/site-id` identity. A caller-supplied durable policy is immutable for an
existing pool. Durable claims require `enable_durable_claims`.

This excerpt belongs inside the workflow that owns the claim and submits the
restart. It is not a standalone recovery workflow for another run's claim:

```python
claim.up_to(
    1,
    pool="nico-host/" + host_machine_id,
    retain_on_failure=True,
    identity=data_hall + "/" + site_id,
    incident_key=incident_key,
    max_attempts=attempt_policy["max_attempts"],
    attempt_window=attempt_policy["attempt_window"],
    cooldown=attempt_policy["cooldown"],
)

# The caller must enforce cause selection, approval, current pending-update
# checks, and persistent incident deduplication before submitting the action.
accepted = nico.dpu_power(
    data_hall, host_machine_id, dpu_machine_id, site_id=site_id,
)
if not accepted.accepted:
    fail("restart was not accepted; preserve the claim and escalate")

recovery = nico.wait_for_dpu_recovery(
    data_hall, site_id, host_machine_id, [dpu_machine_id],
    incident_key, "restart", policy,
)
if not recovery.recovered:
    fail("DPU recovery requires operator review: %s; %s" %
         (recovery.reason, recovery.details))

claim.complete_dpu_recovery(recovery)
```

Use a canonical data-hall name for both the claim identity and monitor. Routing
aliases are resolved before observations, and cannot replace the recorded
identity. Preserve incident history after success: cooldown and attempt limits
are not substitutes for incident-level deduplication.

For firmware, call the observer immediately after the approved host-scoped Set
request, with `action="firmware"`, the complete authoritative list of attached
DPU IDs, and `expected_versions={component_name: approved_version, ...}`. Pass
the typed Set result as `firmware_request=accepted`. Submit Set with the same
`incident_key` as the claim and monitor. The receipt records the verified site,
host, data hall, incident, workflow run, and actual HTTP submission/acceptance
times; dictionaries, foreign runs, other incidents, and Clear receipts cannot
establish firmware recovery. The observer reads every listed DPU and rejects a
host/DPU-set mismatch. Inventory component names must be unambiguous; each
expected component must be present and exactly match the approved baseline on
every DPU. Maestro does not infer a latest version or select a site release.

## What establishes success

Restart needs an observed approved down state followed by ready states and a
stable span of healthy observations. An already-healthy target with no observed
down state never completes the claim. A fast restart whose down transition is
missed requires operator review; no synthetic transition is inferred.

Firmware needs an observed firmware-update request for every affected DPU whose
NICo `requested_at` falls within that accepted Set receipt's submission window.
Missing, invalid, future, earlier, or later timestamps and non-firmware
requests cause escalation without completing the claim. This requires
synchronized worker/Core clocks; uncertain clock ordering is handled by
operator review. Each matching request must be followed by no listed request,
approved host/DPU ready states, expected inventory, and stable health. If
requests complete before the observer sees them, the monitor cannot prove
progression and times out. A missing request or matching old inventory alone
never establishes a completed update.

Health needs a nonempty required source, every required success probe, no alerts
across returned DPU reports, a fresh Core DPU observation timestamp, and a valid
fresh report timestamp. Both timestamps must follow the start of monitoring.
Future, missing, stale, or duplicate required-source reports are rejected. The
stable interval follows the oldest required observation timestamp across all
DPUs, so repeated reads of a cached report do not extend it. Health failures,
regressing timestamps, gaps beyond the freshness limit, and read errors reset
the stable interval.

## Failure, cancellation, and operator recovery

Each read activity has one attempt and is bounded by the remaining overall
window. The workflow retries transient reads with bounded exponential backoff;
it escalates after the consecutive failure budget. Permanent API or identity
errors and approved terminal states escalate immediately. The overall deadline
includes queueing and reads. Cancellation propagates and never cancels an action
that NICo already accepted.

The typed result contains `recovered`, `reason`, host/DPU IDs, incident key, and
JSON `details` containing the last observation or read error. Failed recovery
also produces a structured error in workflow history. Callers must fail or
otherwise surface the escalation result to their existing operator channel;
returning it must not be reported as remediation success. This module does not
create or send external tickets or messages.

`claim.complete_dpu_recovery()` accepts only the fresh typed result from the
same Temporal workflow and run. It rejects failed or expired evidence,
caller-created dictionaries, a foreign owner, and mismatched resource identity
or incident. Verified completion starts the recorded cooldown. Claim cleanup
never releases a durable reservation on timeout, cancellation, or failure.
The observer and completion binding do not remove NICo allocation protection,
clear reprovision requests, delete incident history, or initiate another action.

An uncertain host remains quarantined by its durable claim and NICo protection.
Operators must inspect action history, current identity, pending requests,
inventory, and fresh health before any unblock or new disruptive attempt. A
new workflow/run or incident key cannot take over the retained claim. Automated
operator takeover is intentionally not exposed by this API.

## Validation and rollout

Tests cover current identity and full firmware scope, read-only requests,
required health and inventory, stale/cached/future reports, flapping and gaps,
bounded retries, deadlines, cancellation, typed evidence, owner-only completion,
idempotency, and cooldown. Unit tests do not establish deployed lifecycle or
health-source semantics. Review the site contract, verify compatibility with an
approved unassigned canary, and validate failure escalation before enabling
automation.
