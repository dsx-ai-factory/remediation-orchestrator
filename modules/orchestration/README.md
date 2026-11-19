# Shared orchestration contracts

> **Experimental:** This module explores a shared core orchestration workflow
> that can be extended to multiple workflow concepts, including Break-Fix and
> Screen Test. Its design and APIs may change as concrete modules adopt it.

This package defines the common Go interface and fields for fact-triggered
flows. Fact-driven workflow modules such as Break-Fix and Screen Test extend the
shared `Run` with their own typed context and admission policy.

A **fact-triggered workflow** is a script-defined workflow registered through
`on_fact()` to launch when a provider observation matches its trigger. A
**fact-driven workflow module** is the Go module that supplies `on_fact()`, a
controller, and read-only launch preparation. For example, `breakfix` is a module;
`repair_workflow` registered through `breakfix.on_fact()` is a workflow. One
module can support many workflows.

The package implements registration, fact polling, workflow launch, deadline
reconciliation, and database storage for runs within each tenant. Modules expose
its `on_fact()` binding under their own names, such as `breakfix.on_fact()` or
`screentest.on_fact()`.

## Package structure

`orchestration.go` defines the fact-driven workflow module contract and shared
runtime structures:

| Type | Responsibility |
| --- | --- |
| `Module` | Interface for a fact-driven workflow module: Starlark bindings, schedule declarations, and access to its controller. |
| `Controller` | Owns fact discovery, matching, scheduling, workflow identity, and execution. Retains the fact-driven workflow module's `LaunchLifecycle` implementation. |
| `LaunchLifecycle` | Lifecycle interface implemented by a fact-driven workflow module to prepare workflow launches and handle launch success or failure. |

The module interface is:

```go
type Module interface {
    scriptrt.Module
    core.ScheduleProvider
    OrchestrationController() *Controller
}
```

Every fact-driven workflow module must provide a controller through
`OrchestrationController()`. Embedding `*orchestration.Controller` supplies that
method and the common `on_fact()` function. Alternatively, the module can keep a
named controller field, return it from the accessor, and include the controller's
`ToStarDict()` functions in its own Starlark functions.

The module passes its orchestration type, `LaunchLifecycle`, worker, and
`ControllerConfig` to `NewController`. Embedding the controller also supplies
`ScheduleSpecs()`; the module loader installs the declared polling schedule.
Construction registers the polling workflow and reconciliation activity on the
worker, without creating schedules or starting execution.

`controller.go` implements polling and launch, `facts.go` implements selector
validation and observation identity, and `reconcile.go` follows up pending runs.
`run.go` defines the persisted `Run`, ingestion states, and `RunStore`.

### Controller configuration

An execution-enabled module constructs the controller with its infrastructure:

```go
controller, err := orchestration.NewController("breakfix", module, w,
    orchestration.ControllerConfig{
        Runtime: &orchestration.ControllerRuntime{
            Graph:            graph,
            Store:            scriptStore,
            Runs:             orchestration.NewRunStore(pool),
            WorkflowExecutor: executor,
            ExecuteWorkflow:  maestro.ExecuteWorkflow,
        },
    })
```

The variables above represent dependencies supplied by the concrete module.
`WorkflowExecutor` resolves tenant-qualified identities; `ExecuteWorkflow`
launches the selected script revision. All runtime dependencies must be supplied
together. The graph and store operations use the tenant from the execution context.

| Setting | Default | Purpose |
| --- | --- | --- |
| `PollInterval` | One minute | Interval between scheduled reconciliation passes. |
| `ActivityTimeout` | Five minutes | Start-to-close and schedule-to-close limits for the reconciliation activity. |
| `IngestionTimeout` | Five minutes | Admission deadline measured from insertion of a new run. |
| `Runtime` | `nil` | Registration-only construction; no polling schedule is declared. |

Durations must not be negative; zero selects the default. Registration-only
construction still requires a worker and registers the same handlers, so a
capturing worker can discover them. Reconciliation requires a configured runtime
and an explicit tenant UUID in context.

Concrete modules preserve the controller's bindings and `StarTypes()` when adding
their own. They implement read-only launch preparation and admission activities; no
subject schema or subject-resolution method is required. This branch does not
wire a concrete Break-Fix module or a Slurm catalog into the loader.

## Storing orchestration runs

`RunStore` saves and updates execution details in the
PostgreSQL `orchestration_runs` table.

| Method | Behavior |
| --- | --- |
| `Insert` | Creates an `INGESTING` run or returns the existing run for a duplicate identity. |
| `Get` | Reads a run for the current tenant and selected module. |
| `GetForUpdate` | Reads and locks a run until the caller's transaction ends; requires a transaction-backed store. |
| `MarkLaunchAttempted` | Records the first executor attempt for an undecided run before its deadline; repeated calls conflict. |
| `SetTemporalRunID` | Records the confirmed Temporal execution ID. |
| `TransitionIngestion` | Records the admission outcome, reason, and completion time. |
| `ListPending` | Reads all `INGESTING` runs, unconfirmed `ACCEPTED` runs, and attempted but unconfirmed `INGESTION_TIMEOUT` runs, ordered by creation time and ID. |
| `DiscardUnlaunched` | Deletes the original run by ID after a definite pre-start deferral, allowing `INGESTING` or `INGESTION_TIMEOUT` with no confirmed Temporal ID. |

Operations require a tenant UUID in context. Repeated inserts, confirmations, and
admission decisions preserve identical values and timestamps; conflicts are rejected.
`MarkLaunchAttempted` rejects repeats so an existing attempt cannot authorize another
executor call. If acceptance also
creates a module-specific record, both changes must commit in the same database
transaction. A separate module-specific record is optional.

`TransitionIngestion` records the supplied decision without enforcing the deadline.
Admission activities should lock the run with `GetForUpdate`, check its deadline
and eligibility, and commit their decision in the same transaction. Reconciliation
uses conditional transitions so a concurrent committed decision is preserved.

## Controlling workflow launch

Fact-driven workflow modules implement `orchestration.LaunchLifecycle` to customize
workflow launch preparation and best-effort outcome reporting:

```go
type LaunchLifecycle interface {
    PrepareFactLaunch(context.Context, *scriptrt.Entrypoint, Trigger, *knowledge.Fact, string) (*PreparedLaunch, error)
    FactLaunchSucceeded(context.Context, *PreparedLaunch, client.WorkflowRun) error
    FactLaunchFailed(context.Context, *PreparedLaunch, error) error
}
```

The controller calls `PrepareFactLaunch` with the entrypoint, trigger, observation,
and deterministic workflow ID after inserting the authoritative `INGESTING` run.
Preparation may read that run and other data, validate inputs, and build an
in-memory domain context. It must not write persistent state, reserve resources,
or mutate external systems. Preparation runs before Temporal starts and has no
durable retry or cleanup mechanism. It returns workflow inputs in
`PreparedLaunch.Args`; `(nil, nil)` skips launch. Temporal records these arguments
when the workflow starts and restores them during replay. There is no separate
in-memory state passed between launch hooks.

Persistent module changes and external mutations belong in workflow activities,
using idempotent operations where retries can repeat work. When acceptance creates
an initial domain record, that creation and the ingestion transition must commit
in the same database transaction.

Preparation finishes before Temporal starts. A preparation error records
`INGESTION_FAILED`; the controller does not automatically retry preparation.
Immediately before calling the executor, the controller persists `LaunchAttemptedAt`.
If that write fails or the run is expired, decided, or already attempted, it does
not call the executor. A crash between recording the attempt and calling the
executor leaves an uncertain start, which reconciliation handles conservatively.
After a confirmed start, the controller saves `TemporalRunID`. If saving that ID
fails, reconciliation recovers it from Temporal without preparing or launching
again. `FactLaunchSucceeded` reports a confirmed start even when saving the run ID
fails. `FactLaunchFailed` reports definite start failures and pre-start deferrals
after successful preparation; it does not report uncertain starts, preparation
errors, or skips. Both hooks may emit metrics or report outcomes, but must not
perform required cleanup or essential bookkeeping. Return nil when reporting is
unused. Hook errors are returned alongside bookkeeping errors without undoing a
start or preventing a deferred claim from being discarded. Hooks have no durable
retries and reconciliation does not replay them, so reporting may be lost on a
process crash. Persistent bookkeeping belongs in workflow activities. Admission
and workflow completion are separate from launch.

Before querying facts or inserting a run, `launchAvailable` checks workflow and
maintenance disable flags. Circuit-breaker counting, trip, and reset checks remain
in the executor.

The start request pins the indexed `ScriptID`. Argument preparation uses that
revision's recorded transitive `load()` dependencies; missing recorded imports
fail preparation instead of resolving to latest. The request uses
`core.WithAuthoritativeWorkflowID()` to preserve the controller's identity even
when the script defines its own ID function. Temporal reuse and conflict policies
reject duplicate executions. A definite pre-start rejection due to disabled
workflows, an open circuit breaker, or a concurrency limit directly discards the
unlaunched run, even if reconciliation has concurrently marked it timed out.
Deletion matches the original run ID to preserve any replacement claim; accepted,
skipped, and confirmed runs are protected. Uncertain starts never take this path.
Read-only preparation leaves no module state to clean up. After a
successful deletion, a later poll can retry. If deletion fails, the claim remains;
the current controller does not durably retry that deferred deletion.
An uncertain start keeps its run and is reconciled by workflow ID without another
start.

Reconciliation obtains the Temporal client from the activity or execution
context. Direct callers outside an activity must attach a client through
`temporalutil.WithClient` or a Temporal runtime context. A missing execution task
queue prevents run creation; dynamic dispatch uses the activity or execution
context's task queue when the capturing worker has none.

A workflow that commits `SKIPPED` before an uncertain start is confirmed can retain
an unset `TemporalRunID`: skipped runs are excluded from `ListPending`. Its skip
and duplicate suppression still take effect.

Preparation receives the provider's `knowledge.Fact` directly. `System` identifies
the source, `SystemKey` identifies its fact, and `Properties` preserves repeated
values as typed entries. Preparation must treat the fact and its properties as read-only
and put derived values in `PreparedLaunch.Args`. `Run.FactObservedAt`
uses the fact's `ValidFrom`, independently of poll time.

## Extending a flow context

A flow context is a module-defined struct holding data for one workflow
execution. This illustrative context embeds `orchestration.Run` to include its
shared fields:

```go
type RepairFlow struct {
    orchestration.Run
    AssetSerial string
}
```

`RepairFlow` is an example type. Each fact-driven workflow module defines its own
context fields.

Embedding does not save the context automatically. `RunStore` saves the shared
`Run` fields in `orchestration_runs`; the module decides how to store any extra
fields. Temporal also serializes a context passed as workflow input through
`PreparedLaunch.Args` when the workflow starts.

Build the context in memory during preparation. Persist any domain-specific
records from workflow activities, with the initial record committed atomically
with acceptance. Read-only preparation removes module cleanup requirements;
recovery of the controller's own run claim and uncertain Temporal starts remains
the controller's responsibility. This contract alone does not implement recovery
for interrupted preparation or failed deferred deletion.

`LaunchLifecycle` is implemented by a fact-driven workflow module and defines
read-only preparation independently of the execution data.

## Registering a fact-triggered workflow

### Provider selectors and workflow registrations

Providers expose named `knowledge.Fact` selectors through `knowledgestar.FactCatalog`,
without importing orchestration. A selector contains `System` and fixed
`Properties` to filter observations. It carries no database ID, tenant, system
key, or validity timestamps. Those fields belong to individual observations.
Catalog names are labels; they do not implicitly add graph filters.

For example, a provider whose observations include a `fact_type` property can
publish this catalog:

```go
catalog, err := knowledgestar.NewFactCatalog(map[string]*knowledge.Fact{
    "node_state": {
        System: "slurm",
        Properties: []knowledge.Property{
            {Type: "fact_type", Value: "node_state"},
        },
    },
})
```

The provider exposes `catalog` as `"facts"` in `ToStarDict()` and includes
`knowledgestar.StarTypes()` in its `StarTypes()` result. The `knowledgestar`
package is imported from `sdk/knowledge/starlark`. The catalog snapshots its
inputs. Its Starlark adapter exposes `name`, `system`, and
`properties` (property names mapped to lists of fixed values), preserving the
underlying `*knowledge.Fact` for registration.

`fact_type` is an ordinary graph property, not a required discriminator. The
current Slurm publisher does not emit it. A catalog for that publisher would use
`"node_state": {System: "slurm"}` to select Slurm observations without a property
filter. Adding `fact_type` to a selector requires publishing that property too.
An empty fixed-property list selects all observations from the system.

### Registration API

Scripts select one provider selector and additional match conditions:

```python
def repair_drained_node():
    pass

repair_workflow = register_workflow(repair_drained_node)

breakfix.on_fact(
    callback_name="repair_slurm_drain",
    workflow=repair_workflow,
    source="slurm",
    fact=slurm.facts.node_state,
    match={"state": "DRAIN"},
)
```

The provider catalog in this example is illustrative; this increment does not
wire a catalog into the Slurm module. Each matching observation is considered
independently, so several drained nodes can produce separate runs.

| Argument | Meaning |
| --- | --- |
| `callback_name` | Required name, unique across all `on_fact` registrations in the script, including different workflow modules. |
| `workflow` | Workflow object returned by `register_workflow`. |
| `source` | Required loaded provider name; must equal the selector's `System`. |
| `fact` | Named Knowledge Graph selector selected from the provider's catalog. |
| `match` | Optional dictionary of exact string property values; defaults to `{}`. Every specified property must match an observation value, in addition to the selector's fixed properties. |

The controller validates names, selector shape, source availability and ownership,
string match properties, top-level use, and duplicate callbacks. Match property
names must be nonempty; no declared property schema restricts their names.
Misspelled match keys can therefore register but match no observations.
Required properties and cardinality are not declared in the catalog.

Registration runs during metadata validation and ordinary script loading, and
rejects calls from a running Temporal workflow. Declarations reconstructed during
workflow script loading do not launch or persist an execution.

Registration creates a `scriptrt.EntrypointTypeOnFact` entrypoint. Its `opts`
contains a typed `Trigger` with `Source`, `FactName` (the catalog label), `Fact`
(the graph selector), and `Match`. The selector and match dictionary are
snapshotted at registration. Entrypoint options also retain `orchestration_type`
so each controller polls only its own callbacks. The existing
`core.PersistEntrypoints` path persists discovery metadata after script loading; options are reconstructed from the script.

### Observation validation

Before creating a run, orchestration checks the observation's tenant and
system, selector and match conditions, nonempty `SystemKey`, and populated
`ValidFrom`. These establish dispatch identity without interpreting the payload.
Malformed matching observations are reported without preventing other valid
observations from being processed. Nil observations or results from another
tenant reject the entire query result before any of its observations launch.

The provider owns publication correctness. Break-Fix or its Starlark workflow
owns required diagnostic properties, identity lookups, and repair eligibility
checks during admission. Orchestration does not resolve cross-provider identity
or require subject-validation methods from concrete modules.

## Flow and script identity

`OrchestrationType` identifies the kind of orchestration implemented by a
fact-driven workflow module. Examples are:

| Value | Meaning |
| --- | --- |
| `breakfix` | Repair admission and remediation for a physical asset. |
| `screentest` | Qualification admission and testing for selected nodes. |

`NewController` fixes this identity for a workflow module. `Run` retains it
for shared storage, uniqueness, and metrics. `Trigger` contains only the
script-selected provider selector and matching conditions.

Multiple scripts and workflows can use the same orchestration type. For example,
two repair scripts can both use `breakfix` while having different `ScriptID`,
`CallbackName`, and `WorkflowName` values. The field is a string; this
package does not maintain a registry of allowed type names. `NewController`
requires a nonempty type and binds it to the shared registration implementation.

| Field | Meaning | Slurm-driven repair example |
| --- | --- | --- |
| `ID` | Database-generated orchestration run UUID. | `11111111-1111-4111-8111-111111111111` |
| `TenantUUID` | Tenant that owns the run. | `22222222-2222-4222-8222-222222222222` |
| `OrchestrationType` | Fact-driven workflow module consuming the observation. | `breakfix` |
| `ScriptID` | UUID of the exact script revision. | `33333333-3333-4333-8333-333333333333` |
| `ScriptName` | Script containing the registration. | `breakfix.star` |
| `CallbackName` | First argument to `on_fact()`, identifying this trigger. | `repair_slurm_drain` |
| `WorkflowName` | Registered workflow function. | `repair_drained_node` |
| `WorkflowID` | Deterministic identity derived from registration and fact observation. | `breakfix-<deterministic hash>` (illustrative format). |
| `TemporalRunID` | Temporal execution ID, absent before start confirmation. | `44444444-4444-4444-8444-444444444444` after confirmation; `null` beforehand. |

The database enforces uniqueness for `TenantUUID`, `OrchestrationType`, and
`WorkflowID`.

## Triggering observation identity

A run identifies its triggering provider record using tenant, `Source` (the
observation's `System`), and `SystemKey`. The version is identified by
`FactObservedAt`, copied from `ValidFrom`. No separate subject kind or subject key
is stored or extracted from observation properties.

| Field | Meaning | Slurm-driven repair example |
| --- | --- | --- |
| `Source` | Observation's `System`. | `slurm` |
| `Fact` | Selected provider catalog label. | `node_state` |
| `SystemKey` | Provider's identifier for the published fact. | `node-001` |
| `FactObservedAt` | Queried fact's `ValidFrom` timestamp. | `2026-01-01T10:00:00Z` |

Each registration consumes one provider's observations independently. A workflow
that needs a node registry identity can look it up through that module's API or
query the graph itself. That interpretation belongs to the workflow module or
its Starlark script.

### Why retain the fact observation timestamp?

The record captures the fact observation that triggered admission. For the same registration
and provider fact, the behavior is:

| Observation | Fact's `ValidFrom` | Admission behavior |
| --- | --- | --- |
| First observation | `2026-01-01T10:00:00Z` | Eligible to start a flow. |
| Repeated poll of that version | `2026-01-01T10:00:00Z` | Suppressed as a duplicate. |
| Observation of a later version | `2026-01-01T10:15:00Z` | Eligible to start another flow. |

The deterministic workflow identity includes the tenant, orchestration type,
script name, callback, provider system, system key, and fact version time.
Script revisions share this identity, so editing a script does not readmit the
same observation; `Run.ScriptID` records the revision that actually launched.
Use the fact's version timestamp consistently; substituting the current poll time would give each
observation a new identity. `FactObservedAt` records the fact observation timestamp;
`Fact` holds the catalog label. The record does not contain a fact payload
snapshot.

Each controller pass queries each distinct provider selector once, then evaluates
its registrations. Query sharing uses the system and all fixed property filters;
filter order, duplicate identical filters, catalog labels, and per-registration
match conditions do not create separate queries. Since graph queries match any
supplied property, the controller queries one fixed property for candidates and
checks every fixed filter in memory. This preserves conjunction semantics and
avoids duplicate property rows from graph queries with several filters. A selector with no property
filters queries that provider's observations directly. Disabled workflows,
including maintenance pauses, are checked
before creating runs. Duplicate run identities never start another execution.
An uncertain Temporal start is reconciled by its deterministic ID without
starting another execution.

## Ingestion lifecycle and timestamps

Ingestion determines whether a triggering fact is admitted to a workflow
module's flow. The lifecycle begins in `INGESTING` and ends in one of
these outcomes:

| State | Meaning |
| --- | --- |
| `INGESTING` | Awaiting admission; no decision has committed. |
| `ACCEPTED` | Admission committed; any initial module-specific record committed in the same transaction. |
| `SKIPPED` | Admission ended without accepting the fact for module execution. |
| `INGESTION_FAILED` | Ingestion failed before acceptance or skipping. |
| `INGESTION_TIMEOUT` | The ingestion deadline expired before a decision. |

Acceptance finishes ingestion; `ACCEPTED` remains unchanged when the workflow ends.
`IngestionCompletedAt` records the admission decision time. Temporal tracks
execution status; `orchestration_runs` stores no repair outcome.

| Field | Meaning | Example |
| --- | --- | --- |
| `IngestionState` | Admission status, independent of module execution status. | `INGESTING`, then `ACCEPTED` after admission commits. |
| `IngestionReason` | Explanation of the admission outcome. | `Slurm drain candidate passed local repair policy`; a skip could say `node already has an active repair`. |
| `IngestionDeadline` | Absolute cutoff for an admission decision. | `2026-01-01T10:10:00Z` for a ten-minute timeout starting at `10:00`. |
| `CreatedAt` | Database timestamp when the run was inserted. | `2026-01-01T10:00:00Z` |
| `LaunchAttemptedAt` | Timestamp recorded before the executor call; `null` means no attempt was recorded. | `2026-01-01T10:00:01Z`; populated even if the executor rejects the request. |
| `UpdatedAt` | Timestamp of the last bookkeeping change. | `2026-01-01T10:01:00Z` when acceptance commits. |
| `IngestionCompletedAt` | Time of acceptance, skipping, ingestion failure, or timeout. | `2026-01-01T10:01:00Z` after acceptance; `null` while ingesting. |

A timeout configuration would use `time.Duration`, such as five minutes. The
record retains the computed deadline: ingestion starting at `10:00` with a
five-minute timeout has a deadline of `10:05`. Retries against the same stored run
retain that deadline. Definite pre-start deferrals discard the unlaunched run;
recreating it on a later poll establishes a new deadline. Uncertain starts retain
the existing run and deadline for reconciliation.

Reconciliation marks executions that end without an admission decision as failed;
Temporal timeouts and expired ingestion deadlines become `INGESTION_TIMEOUT`.
It preserves committed acceptance
and skipping decisions. An unknown launch outcome remains reconcilable after an
ingestion timeout; late confirmation does not change that admission outcome.

Runs with no recorded attempt or confirmed execution expire without a Temporal
query. Known-unlaunched `INGESTION_TIMEOUT` runs remain stored but are excluded
from future pending reconciliation. Attempted, unconfirmed timeouts continue to
be described so late starts can be recovered. This does not cancel or relaunch
an execution, or retry failed deferred deletion.

`IngestionReason` has no application-level length limit. The run store uses
PostgreSQL `text` without a declared character limit.
