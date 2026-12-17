# Break-Fix admission

> **Experimental:** This module applies the shared orchestration controller to
> repair admission. Its APIs may change as repair workflows adopt it.

Break-Fix exposes `breakfix.on_fact()` and supplies a provider observation dictionary
as the workflow argument named `repair`. The shared controller owns fact polling,
workflow identity, launch, and ingestion reconciliation. The workflow owns repair
eligibility and operations.

Enable it explicitly in tenant configuration:

```toml
[modules.breakfix]
poll_interval = "1m"
activity_timeout = "5m"
ingestion_timeout = "5m"
```

Break-Fix embeds `orchestration.ControllerConfig`, sharing its timing settings
and validation while keeping runtime dependencies separate. Each tenant can set
these values independently. Omitted timing fields use these defaults.
Configuration enables the module;
scripts must also register triggers through `breakfix.on_fact()`.

## Provider registration

A loaded provider must publish Knowledge Graph observations and expose named
selectors through `knowledge/starlark.NewFactCatalog`. Slurm registers
`slurm.facts.node_state` with `System="slurm"` and the fixed property
`fact_type="node_state"`. Publishing this property creates new fact versions for
all nodes in the cluster, so publication is gated by `publish_fact_type`
(default: `false`). Enable it in the tenant's configuration:

```toml
[modules.slurm]
publish_fact_type = true
```

The Slurm onboarding form exposes the same experimental checkbox. With
dynamically loaded tenant modules, an activated configuration change takes
effect in the next Slurm sync. A sync already running keeps its existing value.
Statically loaded deployments require a worker restart. Existing observations
match after the next successful sync with publication enabled; observations
without the property do not match. Changing this setting creates a new version
of each affected fact, so enable tenants gradually. Seed data leaves publication
disabled by default; seed helpers can explicitly opt in for tests.

The provider registers `knowledgestar.StarTypes()` in its `StarTypes()` and exposes
its catalog as `facts` in its Starlark bindings. See the
[shared orchestration documentation](../orchestration/README.md#provider-selectors-and-workflow-registrations)
for the full provider contract. Catalog selectors use `knowledge.Fact`; they do
not declare subject kinds or payload schemas. Workflows validate any properties
they require.

## Workflow admission

```python
def repair_asset(repair):
    """Admit a resource for repair.

    Args:
        repair: dict[string:any], The triggering provider observation.
    """
    if "maintenance" in repair["properties"].get("reservation", []):
        breakfix.skip(repair, reason="node reserved for maintenance")
        return

    repair = breakfix.accept(repair, reason="resource meets local repair policy")
    print(repair["source"], repair["system_key"])
    # Run diagnosis and remediation after acceptance.

repair_workflow = register_workflow(repair_asset)
breakfix.on_fact(
    callback_name="repair_slurm_drain",
    workflow=repair_workflow,
    source="slurm",
    fact=slurm.facts.node_state,
    match={"state": "DRAIN"},
)
```

`breakfix.on_fact()` validates the workflow inputs during script loading.
Break-Fix passes `repair` as the only positional argument, so the workflow must
declare `repair` as its first positional parameter and document it exactly once
under `Args` as `dict[string:any]`. Additional parameters must have defaults and
be documented under `Kwargs`; they keep their defaults when Break-Fix launches
the workflow. Incompatible registrations fail before any orchestration run is
created.

| Signature | Result |
| --- | --- |
| `def f(repair)` | Accepted |
| `def f(repair, region="local")` | Accepted |
| `def f(repair, *, region="local")` | Accepted |
| `def f(region="local", repair=None)` | Rejected: the repair dictionary would bind to `region` |
| `def f(*, repair)` | Rejected: `repair` is keyword-only |
| `def f(repair, region)` | Rejected: Break-Fix cannot supply `region` |

`repair` documented as `any`, under `Kwargs`, or more than once is also rejected.
Declare the dictionary type explicitly to keep the workflow input contract clear.

The controller launches the workflow for current Slurm facts containing `DRAIN`
in their `state` properties. The workflow
then skips maintenance reservations or accepts the observation and proceeds with
repair. `source` and `system_key` identify the provider record within the tenant.
If repair needs another identity, the workflow must resolve it through the
relevant provider API.

The workflow must decide admission before its ingestion deadline. `accept()` and
`skip()` call `Controller.SetIngestionDecision`, which schedules the shared
`breakfix/transition_ingestion` activity. Each decision is scoped
to the current workflow and tenant; retries of the same decision and reason
return the committed result. A conflicting decision is rejected.

Acceptance commits `ACCEPTED` on the existing `orchestration_runs` row. Skipping
commits `SKIPPED` with a required reason. Both decisions record the Temporal
execution ID, reason, and completion time in the same transaction. New decisions
are rejected after the ingestion deadline while the run is still `INGESTING`;
identical retries of a committed decision still succeed after the deadline. The
shared controller reconciles expired admissions. No additional database migration
or Break-Fix storage is required.

The repair dictionary contains only provider data: `source`, `system_key`,
`observed_at`, and `properties`. Properties group the original fact entries into
lists without discarding repeated values. `observed_at` is a UTC RFC 3339 string
with nanosecond precision. Scripts retain any local values they need; `accept()`
and `skip()` return the original repair dictionary after recording the decision.

Preparation snapshots the provider observation without reading the shared run.
Launch hooks need no additional success or failure bookkeeping. The controller records start
confirmation. Definite pre-start deferrals retain a `BLOCKED` run; later matching
fact polling can claim it with a new ingestion deadline and prepare again.
Uncertain starts remain pending for reconciliation rather than being relaunched.

Polling the same fact version for the same trigger does not launch another
workflow once it is running or has a terminal admission decision. A later version
can launch another workflow for the same provider key, including while the earlier
workflow is running. Scripts own any policy to prevent overlapping repairs.
Break-Fix tracks admission; Temporal tracks execution status. There is no
`complete()` API or stored repair outcome. Scripts own repair operations.

This module does not migrate the existing `history` or `monitor` APIs and UI.
It does not automatically resume nodes or perform provider operations.
