---
title: Nexus service lifecycle
---

# Nexus service lifecycle

The deployment owns the Nexus endpoints and services it provides. A tenant's
module TOML enables a subset. For example:

```toml
[modules.nexus]
```

An empty table opts into the module without enabling any services. To enable a
service, list its endpoint and name:

```toml
[modules.nexus]
services = [
  { endpoint = "inventory", name = "hardware" },
]
```

The deployment publishes an inventory containing only the endpoint/service pairs
it provides:

```toml
revision = 1
description = "release-one"

[[services]]
endpoint = "inventory"
name = "hardware"
```

Tenant TOML is the sole source of tenant access. Publish tenant configuration
through NRO's normal configuration flow; no new deployment inventory revision is
needed to enable or disable a tenant's access to an existing service. The inventory
does not contain tenant identifiers, allowlists, or tenant configuration paths.
A call must pass its recorded tenant policy and find an active deployment service
generation. Enabling an undeployed service does not make it available.

Tenant config edits affect new workflow policy decisions. They do not retire
deployment services or terminate existing runs using their recorded configuration.

Nexus settings use the same module configuration parser and placeholder resolution
as other modules. The constructor receives the parsed configuration. Its ordinary
activities use those values for tenant access checks and discovery. Activity results
record the observed access decision and interface in workflow history; Nexus adds
no fields to tenant configuration snapshots, workflow initialization, or REPL inputs.

## Tenant opt-in and opt-out

Only tenants that apply the Nexus module participate in discovery or gain a
`nexus` script namespace. Without that module, configuration, module bindings and
workflow execution retain their ordinary behavior. Discovery failures, exhaustion,
and cache invalidation for other tenants do not affect them.

The Nexus module owns one deployment-wide discovery workflow on NRO's main
worker. Live module routes and lookup activities register their already parsed
endpoint/service pairs, starting the workflow if necessary. Static module routes
can enroll immediately; dynamic modules enroll through their normal request or
activity context. Constructors, documentation, validation, and offline replay do
not start it. A deployment that never activates Nexus performs no discovery.

Automatic opt-out cleanup is not provided. Removing the module removes its
namespace and routes from newly built tenant runtimes. The shared workflow keeps
previous registrations, descriptions, and deadlines across worker restarts and
continue-as-new. Recreating the discovery workflow clears those registrations;
modules register their configuration again as they become active. Other tenants'
ordinary operations never depend on discovery or satellite health.
Removing a tenant module does not retire a deployment service. Existing workflows
retain their recorded results; later activities still require a configured module
under the ordinary activity-dispatch rules.

## Discover satellite services

A satellite publishes its callable methods from the same registration that
installs its handlers:

```go
if err := nexusdiscovery.RegisterService(w, "hardware", getStock, reserve); err != nil {
    return err
}
```

Here `getStock` and `reserve` are Nexus operations with registered names.
The registration helper adds the synchronous `__nro_describe` operation
automatically. Its reply contains the protocol version, service name, and
registered method names. The method definition belongs to the service version
and is identical for all tenants; tenant TOML controls access to the service.

Participating tenants and configuration revisions share discovery for the same
endpoint/service pair. Repeated loads and tenant grant changes do not rediscover
an enrolled service or reset its deadline. The workflow does not scan tenant TOML
or select tenant configurations. Ordinary module loading supplies the configuration.

Lookup uses an ordinary `nexus/lookup` activity, including from script workflows
and the REPL. It checks the parsed tenant configuration before reading shared
discovery state. Requests cannot enroll arbitrary endpoint/service pairs.

Each service has a four-hour total discovery budget, including time waiting for
an attempt slot. Attempts retry with exponential backoff capped at thirty seconds,
with at most four concurrent attempts across the deployment. The discovery
workflow issues bounded `__nro_describe` Nexus operations on the main worker,
checking endpoint existence through a local activity first. These metadata
operations create no business dependency. Caller cancellation cannot cancel shared
discovery. Worker replacement resumes it from history, preserving cache state and
retry deadlines. Continue-as-new carries registrations, cache entries, retry
deadlines, and flush receipts into the next execution.

A missing, unreachable, or incorrectly implemented satellite does not prevent NRO
startup or unrelated workflow execution. Invalid local configuration still fails
validation. While discovery is pending, calls return ordinary workflow errors
explaining that the service has not been discovered in the current cache generation
and may be unavailable or misconfigured. After four hours they report exhaustion.
Repeated reads and calls do not restart an exhausted job.

Successful descriptions remain cached until an explicit flush or recreation of
the discovery workflow. Every business call observes shared discovery through an
ordinary Nexus lookup activity; caller workflows do not cache service interfaces.
After the discovery workflow acknowledges a flush, subsequent lookups require
successful rediscovery in the new cache generation, including calls in workflows
that previously used the service. Rediscovery is shared per endpoint/service pair,
rather than repeated for each caller. Calls
whose lookup already completed may finish using that observation. Replay uses
the activity results recorded in history, including observations from before and
after a flush, without consulting live discovery.
Subsequent satellite outages do not erase a successful description; business calls
use their normal timeouts.

Calls to methods outside the observed interface fail locally and use the constant
`unknown_operation` metric label. The original name remains in the error.
Valid methods keep their registered metric labels. Business workflows do not issue
discovery operations. Endpoint validation, dependency admission, and retirement
protection still apply to business calls, including outages after discovery.
Method lists are not maintained in tenant TOML or the deployment catalog.

## Refresh the shared discovery cache

Use the authenticated, Site-Admin-authorized administrative command:

```sh
maestroctl nexus flush-discovery -deployment deployment.yaml -tenant TENANT_UUID -request-id REQUEST_UUID -wait 2m
```

The request UUID identifies one invalidation. Reuse it when retrying a command
whose result was lost; a duplicate request does not restart discovery again.
Omit `-request-id` to generate a UUID, which the command prints with its status.
Connection, authentication, and Teleport tunnel options match the lifecycle
command below. No database credentials are needed by the client.

The command tells the shared workflow to clear its cache and start fresh
four-hour budgets for all registered services, including exhausted ones.
Registrations retained after tenant configuration changes are included. Old
attempts cannot repopulate cleared entries. Subsequent lookups, including those
from existing workflows, observe pending discovery until rediscovery succeeds.
Replay preserves the observations already recorded in caller histories.

A successful response confirms that the workflow applied the flush and returns
its generation. It does not mean satellite rediscovery has completed. The CLI's
`-wait` bounds the request duration; `-wait 0` uses the caller's request context.
A timeout or API failure is not confirmation: retry with the same request UUID.
The workflow retains flush receipts across worker replacement and continue-as-new
so repeated requests do not reset discovery again. The status endpoint is
`GET /api/v1/nexus/discovery/flushes/REQUEST_UUID`. Receipts belong to the shared
workflow's state: manually recreating it clears them along with registrations and
cached descriptions.

## Retirement contract

Retirement operates on endpoint/service pairs. Application versions and backward
compatibility within a service remain the service owner's responsibility. A catalog
revision identifies an inventory change; a service generation identifies an
availability period between introduction and retirement.

An administrator first plans a removal to inspect recorded dependent workflow/run
IDs. To let existing workflows finish naturally, keep the service available and
repeat the plan before applying. Administrators can also accept removal while
dependent runs remain active. Applying retirement blocks new dependency admission
and starts terminating the recorded dependent runs; the CLI's `-wait` option waits
for that reconciliation, rather than allowing those runs to finish naturally.

Dependency records describe admitted runs and can include closed executions until
background reconciliation settles them. They are not an exhaustive prediction of
future calls. A zero outstanding count means recorded dependencies on retired
generations have been settled.

Once an endpoint/service is removed, subsequent calls that need it can fail through
the normal Nexus error or timeout paths. This includes historical workflows reset
after retirement. A reset can replay a completed admission without registering its
new run ID, so that run may not appear in the plan or retirement count and may not
receive an explicit retirement termination. Retirement does not intercept resets
or restore removed services. Replayed completed calls use their recorded results;
a reset run that never calls the removed service again can still finish.

## Validate and publish

Run NRO's migrations before using the lifecycle command. The command accesses
live state through NRO's authenticated API; the deployment runner needs no
database credentials. All lifecycle endpoints require deployment-level Site Admin
authorization because the inventory spans tenants and can terminate workflows.

Pass the same `deployment.yaml` connection settings used by script deployment.
The routes belong to the Nexus module. Select a tenant applying that module with
`-tenant TENANT_UUID`, or omit the flag if the server's default tenant applies it.
The selected tenant is a routing context; these deployment-wide operations still
require Site Admin authorization.
Bearer and nvproxy deployments use the existing client-credentials environment
variables or `MAESTRO_TOKEN`. For Teleport, pass `-tunnel APP=ADDRESS` for the
application configured in `deployment.yaml`. The identity must have Site Admin
access; tenant script-management permissions alone do not grant lifecycle access.

```sh
maestroctl nexus -deployment deployment.yaml -tenant TENANT_UUID -manifest nexus.toml
```

This read-only plan prints removed services and known dependent
workflow/run IDs. Any removal makes planning exit unsuccessfully, even if the
current workflow sample is empty. Review it and explicitly accept its exact
token when applying:

```sh
maestroctl nexus -deployment deployment.yaml -tenant TENANT_UUID -manifest nexus.toml -apply -accept-removals TOKEN -wait 5m
```

Additions need no acceptance token. Repeating an identical revision is safe.
Every changed inventory must have a higher revision, including rollbacks.
A stale NRO replica does not publish configuration at startup and cannot
restore an older catalog. The acceptance token binds both the proposed catalog
and its predecessor revision; a concurrent deployment invalidates the plan.

For additions, provision the endpoint and handlers before publishing availability.
For removals, publish the accepted retirement **before** deleting the endpoint
or stopping a removed handler. Wait for the command to succeed before
deregistering the satellite. A timeout means retirement remains pending:
keep the registration and retry the identical apply command. The durable state
continues reconciling while the caller is disconnected.

The module-owned process-local task reconciles durable retirements every minute
after a live module entry point supplies its Temporal client and namespace. It can
continue after a tenant removes the module. After an NRO restart, activate Nexus
again before expecting pending retirements to resume. Keep a Nexus-enabled tenant
for administrative routing and maintenance while retirements are outstanding.

## Replay compatibility

Deployment replay runners should load the **proposed** inventory with
`nexuslifecycle.LoadCatalog` and validate each history with
`nexuslifecycle.CheckHistory` before deterministic replay or analysis. This explicit
Nexus check does not modify the ordinary script workflow replay runner.

This checks recorded service dependencies in addition to determinism.
Historical tenant configuration is still used to reproduce execution and its
recorded access decisions; it is not copied into the proposed inventory.
A missing deployment dependency fails with
its tenant, endpoint/service and history event ID. Histories with business Nexus
commands but no recorded tenant admission require explicit review. Only the
reserved metadata operations of the shared discovery workflow are exempt from
business dependency checks.

Include the proposed inventory in the replay test inputs and cache key. Histories are samples, so the live catalog removal
gate must also run; passing replay alone never authorizes removal. Accepted
incompatible replay results must use the deployment pipeline's explicit test
waiver process; acceptance of a live retirement does not silently bypass
determinism checks.

## Runtime guarantees

Before its first call to each service, a workflow records its exact namespace,
workflow ID and run ID in PostgreSQL when its admission activity executes.
Admission and retirement lock the same catalog row. A racing admission either
registers a dependency that retirement sees, or is refused. Dependencies remain
associated with the admitted run after an operation finishes, since that run may
call the service again. A reset that replays completed admission does not execute
that activity again; the new run is subject to the reset behavior described above.

Retirements are durable tombstones. Re-enabling a service creates a separate
deployment service generation; an unfinished old retirement cannot select new
runs. Removing a deployment service retires that generation for every tenant.
Tenant identity is stored on dependency records for attribution, without
granting tenant permissions. Unrelated services behind the same endpoint
continue working.

The reconciler uses Temporal's external termination API with a reason naming
the service, endpoint, scope and deployment revision. It does not depend on the
caller processing another workflow task, so it can terminate a caller stuck on
a rejected Nexus scheduling command. Closed executions are settled without
termination. The same background reconciler checks dependencies while services
remain enabled, settling closed or missing runs before a future deployment needs
to consider them. Running workflows retain their dependencies. Checks use bounded
batches, prioritize retirements, and rotate through the least recently checked
records so long-running executions do not block cleanup of later records.
Transient Temporal errors leave work pending for retry.

Termination skips workflow cleanup and does not undo external effects or
guarantee that satellite work has stopped. The deployment operator must handle
external cleanup separately. Catalog and dependency records are retained for
audit; storage retention should follow the deployment's workflow retention
requirements. Lifecycle records have UUID identities and creation/update timestamps.
For settled dependencies, `updated_at` records when settlement occurred, so retention
can measure age from settlement rather than the start of a long-running workflow.
Unsettled dependencies must remain available to retirement reconciliation.

An unavailable handler, network outage, failed registry lookup, or revoked
Temporal credentials never creates a retirement. These continue through the
normal error/retry/timeout paths. Directly deleting endpoints outside this
protocol bypasses the compatibility gate; publish an accepted removal to
retire their indexed dependents.
