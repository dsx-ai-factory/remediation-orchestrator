<a id="insights-module-for-maestro"></a>

# Insights Module for Remediation Orchestrator

<!-- module-catalog:start -->

> **Prerequisites and limitations** — [Module catalog](../../docs/docs/reference/module-catalog.md)
>
> **`insights`: Documented setup.** Host views combine recorded history with optional inventory and scheduler integrations.
> Prerequisites: Configure history and metrics, then adapt attendability rules and optional inventory to your deployment.
>
> Setup guidance does not establish QA validation or production support.

<!-- module-catalog:end -->

The Insights module tells you what state every host in a deployment is in and how well breakfix automation is handling broken hosts. It runs scheduled workflows that combine Slurm node data, the breakfix history recorded by the history module, and optional machine inventory data, and it publishes the results as metrics, dashboards and APIs.

## Requirements

- **history** and **metrics** modules: required. Insights reads breakfix history and publishes OpenTelemetry metrics.
- **slurm** module: optional. Without it, the scheduled run only determines inventory machines and hosts known from breakfix history; Slurm metrics, irregular hosts, recidivism metrics and domain availability are skipped.
- **Machine inventory**: optional. A loaded module that implements `hostinventory.Provider` supplies machines that are not managed through Slurm (see [Machine Inventory](#machine-inventory)).
- **recidivism** module: optional. When loaded, recidivous hosts are reported as well.

Multitenant runtimes do not pass either optional dependency to insights yet, so there it reports Slurm and history hosts only, without recidivism.

## What It Provides

| Kind | Name | Purpose |
| --- | --- | --- |
| Page | `/insights/host-determination` | Host determination and irregular hosts, with per-irregularity remediation help |
| Page | `/dashboards/operator` | Operator dashboard |
| API | `GET /api/v1/insights/host_determination` | Determination of every host |
| API | `GET /api/v1/insights/irregular_hosts` | Hosts in an unexpected state |
| API | `GET /api/v1/insights/recidivous_hosts` | Hosts that repeatedly enter breakfix |
| API | `GET /api/v1/insights/node_routed` | How automation routed nodes that entered breakfix |
| Starlark | `insights.get_allowed_tags()` | The drain-reason tags breakfix automation may pick up |

Metrics:

| Metric | Meaning |
| --- | --- |
| `maestro_determination_hosts` | Hosts per determination and subdetermination |
| `maestro_determination_offline_duration_seconds` | How long hosts have been offline |
| `maestro_irregular_hosts` | Hosts per irregularity |
| `maestro_breakfix_automation_duration_seconds` | Time from entering to exiting breakfix, by outcome |
| `maestro_breakfix_operator_duration_seconds`, `maestro_breakfix_engineer_duration_seconds`, `maestro_breakfix_provider_duration_seconds` | Time spent with each owner |
| `maestro_breakfix_automation_assignment_duration_seconds`, `maestro_breakfix_drain_to_triage_duration_seconds` | Time to the first assignment, and from drain to triage |
| `maestro_breakfix_validation_status_count` | Validation outcomes |
| `maestro_recidivious_host_failures` | Failures of recidivous hosts (the metric keeps its historical spelling) |
| `maestro_slurm_hosts`, `maestro_slurm_state_hosts`, `maestro_slurm_state_flag_hosts`, `maestro_slurm_partition_hosts`, `maestro_slurm_reservation_hosts`, `maestro_slurm_multiple_reservation_hosts` | Raw Slurm host counts |
| `maestro_node_routed`, `maestro_node_routed_correctly`, `maestro_nodes_routed_total`, `maestro_nodes_routed_correctly_total` | Routing of nodes through automation |
| `maestro_available_nvl_domains` | Complete and available host domains per domain size |

## Breakfix Effectiveness

Breakfix Effectiveness reads node history events and measures the time from `ENTERED_BREAKFIX` to `EXITED_BREAKFIX`.

**Automation success** means a node entered breakfix and exited without human intervention: in that breakfix run it never reached `ASSIGNED_TO_ENGINEER`, `ASSIGNED_TO_OPERATOR` or `ASSIGNED_TO_PROVIDER`.

The time nodes spend in breakfix automation is tracked by `maestro_breakfix_automation_duration_seconds`:

```
maestro_breakfix_automation_duration_seconds_count{outcome='success|fail'}
maestro_breakfix_automation_duration_seconds_sum{outcome='success|fail'}
maestro_breakfix_automation_duration_seconds_bucket{outcome='success|fail', le='3600'} // duration < 1 hour
```

## Host Determinations

To determine the state of a host, first we identify if it is **attended**, then whether automation considers it **broken**, then whether it is **healthy**, and finally whether it is **utilized**. The order of determination is important.

### Unattended Hosts

Unattended hosts are not handled by breakfix automation. They include these determinations:
- **Not a GPU**
- **CSPU** (provider unavailable)
- **OOS** (out of service) due to maintenance or other reasons. Hosts in a `MAINTENANCE` reservation that was not set by automation fall into this determination
- **Excluded** hosts include hosts in the `FUTURE` Slurm state, or e.g. in an excluded reservation
- Excluded for **development** or testing purposes

Attendability is determined by rules applied to the Slurm data, in particular the host's partition, reservation, reason or hostname. These rules are specific to a deployment and come from `unattendance_rules` (see [Configuration](#configuration)). Without rules, every host is attended.

For example, a deployment might treat these hosts as unattended:
- Hosts outside the GPU partitions are not GPUs
- Hosts in an out-of-service reservation are OOS
- Hosts in a provider-unavailable reservation are CSPU
- Hosts in a development or test reservation are dedicated for development and testing
- Hosts whose drain reason marks them as held for maintenance are OOS

Maintenance mode can be considered a special case where all nodes become unattended.

### Broken Hosts

Broken hosts are attended hosts that automation considers broken. They include these determinations:
- Running an **automated** process such as diagnosis, validation or automated remediation
- Awaiting the **provider** (CSP), for example an RMA
- Awaiting a human **operator** (SRE)
- Awaiting a human **engineer**
- **Quarantined** for bulk action: nodes held pending coordinated remediation rather than handled one by one. Engineers are responsible for moving nodes out of this state
- **Unassigned**: the Slurm state shows the host is broken, but no breakfix history assigns it to an owner

For hosts with breakfix history, Remediation Orchestrator is the source of truth: the determination follows the current owner recorded in the history.

Broken hosts carry the deployment's automation marker in their drain reason while undergoing the breakfix workflow. In some deployments, they are also put in a `MAINTENANCE` reservation.

### Healthy Hosts

Healthy hosts are attended hosts that are not broken. They fall into 3 determinations:
- **Utilized** (running a job) hosts are in the `ALLOCATED` or `MIXED` Slurm state without state flags
- **Unutilized** (idle) hosts are in the `IDLE` Slurm state without state flags
- **Stunned** hosts appear to be in an unhealthy state (such as a `DOWN` Slurm state) but are known to have been healthy and busy in the recent 20 minutes. These hosts are given a grace period to recover before entering breakfix automation. For example, an epilogue health check fails, Slurm reboots the node, and the node comes back healthy before automation is involved. They are tallied as healthy to smooth fluctuation in the health index, since dozens of nodes can enter this state at once

### Host Determination Deduplication

`determineAllHosts` (in `host_determination.go`) is the single entry point for all sources. It indexes Slurm nodes and inventory host summaries separately, then iterates broken node history last — only for hostnames not already covered by either index. This prevents a host that appears in both the broken history and a live source (Slurm or the inventory) from producing duplicate `HostDetermination` entries. Never call `determineOneHost` or `determineOneSummaryHost` outside of `determineAllHosts`.

## Irregular Hosts

Irregular hosts are in a state that does not match what breakfix automation expects, often because something other than automation changed their Slurm data. The Host Determination page explains each irregularity and how to resolve it.

| Irregularity | Meaning |
| --- | --- |
| `NO_WORKFLOW` | History says the host is in a breakfix workflow, but no workflow is running |
| `RESIDUAL_WORKFLOW` | A workflow is running, but history does not show the host in breakfix |
| `UNATTENDED` | A host in breakfix is now unattended according to the rules |
| `HEALTHY` | A host in breakfix is healthy in Slurm |
| `PROTRACTED` | A host has been with automation for more than 12 hours |
| `NOT_PICKED_UP` | A down host has not been picked up by automation for more than 3 hours |
| `NO_REASON_TAG` | A host in breakfix is missing the automation marker in its drain reason |
| `RESIDUAL_REASON_TAG` | A host not in breakfix still carries the automation marker |
| `MAINTENANCE_OWNERSHIP_CONFLICT` | Provider maintenance is ongoing while another owner holds the host |

Insights reports irregular hosts but does not reconcile them; resolving them is left to operators or workflows.

Set `skip_no_workflow = true` to omit `NO_WORKFLOW` hosts from irregular-host
results, including the API, page, logs, and metrics. The default is `false`.
Skipped hosts are not reclassified under another irregularity. This setting does
not change breakfix history, workflow state, or host determination.

## Configuration

Insights carries no deployment conventions of its own. Each deployment describes them in `[modules.insights]`:

```toml
[modules.insights]
# How often host determination and breakfix effectiveness run, in seconds. Default 300.
interval_secs = 300
# Omit NO_WORKFLOW from irregular-host results. Default false.
skip_no_workflow = false
# Rules are evaluated in order and the first match decides. A rule with an empty decision keeps matching hosts attended.
unattendance_rules = [
  'partition   !~ ^gpu$ => NOT_GPU',
  'reservation =~ ^ops_hold_ => OOS',
]
# Drain-reason tags that breakfix automation may pick up. Also returned to scripts by get_allowed_tags.
allowed_slurm_reason_tags = ["AUTO", "HC"]
# Optional links from ticket IDs in history to issue trackers.
jira_issue_base_url = "https://tracker.example.com/browse/"
jira_issue_projects = ["OPS"]
provider_issue_base_url = "https://provider.example.com/tickets/"
provider_issue_prefix = "PROV"
# Leave the prefix empty when provider ticket IDs are numeric or UUIDs.
# Domain availability metric: hosts per complete domain and GPUs per host. 0 disables it.
nvl_hosts_per_domain = 18
nvl_gpu_per_host = 4

[modules.insights.automation_policy]
# Used only when allowed_slurm_reason_tags is not set.
excluded_reason_prefixes = ["[OPS]"]
# Substrings that show automation owns a node; enables NO_REASON_TAG and RESIDUAL_REASON_TAG.
reason_markers = ["[AUTO]"]

[modules.insights.domain_policy]
hostname_like = "rack%"
group_delimiter = "-"
group_part = 1
unavailable_state_pattern = "(DOWN|DRAIN|MAINT|FUTURE)"
unavailable_reservation_pattern = "^ops_"

[modules.insights.node_routed]
# Set to enable the node-routed workflow.
schedule_interval_minutes = 5
query_window_hours = 12
timeout_hours = 6

[modules.insights.dashboard]
# A provider-assigned node counts as overdue after this many hours. Default 336.
overdue_provider_threshold_hours = 336
```

- **Reason eligibility** decides whether a drained host should have been picked up (`NOT_PICKED_UP`) and whether a leftover marker is residual. A reason is eligible when it carries only tags from `allowed_slurm_reason_tags`, the same list scripts read through `get_allowed_tags`. Without that list, a reason is eligible unless it starts with one of `excluded_reason_prefixes`. With no policy at all, every reason is eligible.
- **Reason markers** turn on the marker checks. Without markers, `NO_REASON_TAG` and `RESIDUAL_REASON_TAG` are never reported. When the first marker is a single drain-reason tag such as `[AUTO]`, the Host Determination page offers a REPL command that restores it.
- **Domain policy** applies only when `nvl_hosts_per_domain` and `nvl_gpu_per_host` are set, and the metric is skipped (with an error log) until `group_delimiter` is set. Hosts matching `hostname_like` (default `%`) are grouped by the `group_part`-th field (default 1) of the hostname split on `group_delimiter`. A host is unavailable when any one of its states or reservations matches the corresponding case-insensitive PostgreSQL pattern; each value is matched on its own, so anchors such as `^ops_` apply to every reservation. An empty pattern marks nothing unavailable. Patterns must also compile as Go regular expressions, so a syntax error fails config validation; PostgreSQL-only syntax such as lookahead is not supported.

## Machine Inventory

Machines that are not managed through Slurm can still be determined, using records from a machine inventory. A module provides them by implementing `hostinventory.Provider` (in `sdk/hostinventory`), which returns one `HostSummary` per machine: hostname, GPU count, whether the inventory requests a repair or reports maintenance, whether a workload is running, and a status. The status must use the vocabulary documented on `HostSummary` (`Ready`, `InUse`, `Maintenance`, `Error`, and so on); a provider with different statuses translates them. Insights uses the loaded module that implements the interface; loading more than one is a configuration error, and without one insights determines Slurm and history hosts only.

### Inventory Host Status Mapping

Machines that are not managed through Slurm reach host determination as `hostinventory.HostSummary` records from the loaded module that implements `hostinventory.Provider`. Their mapping lives in `determineOneSummaryHost` (`host_determination_summary.go`). Rows are checked in this order:

| Inventory summary | Determination | Subdetermination |
|---|---|---|
| No GPUs (`CountGPUs == 0`), even with `RequestRepair` | UNATTENDED | NOT_GPU |
| `RequestRepair` set, any status | BROKEN | From history (ENGINEER/OPERATOR/PROVIDER/AUTOMATION/UNASSIGNED) |
| Maintenance flag set (`IsUnderMaintenance`) | UNATTENDED | MAINTENANCE |
| `Ready` (no instance) | HEALTHY | UNUTILIZED |
| `Ready` (has instance) | HEALTHY | UTILIZED |
| `InUse` | HEALTHY | UTILIZED |
| `Maintenance` | UNATTENDED | MAINTENANCE |
| `Initializing` | UNATTENDED | EXCLUDED |
| `Reset` | UNATTENDED | EXCLUDED |
| `Decommissioned` | UNATTENDED | EXCLUDED |
| `Error` | BROKEN | UNASSIGNED |
| `Unknown` | BROKEN | UNASSIGNED |
| anything else | BROKEN | UNASSIGNED |

Providers must translate their statuses into this vocabulary. The `inventory_*` classification paths are stable identifiers queried by dashboards and logs; do not rename them without a coordinated change.

## Indices

The indices measure various aspects of the health of the cluster.

### Cluster Health Index

The cluster health index measures the effectiveness of the operator side of fleet health management, including automation, human operators and human engineers. It excludes the cloud provider side.

```
                               {Healthy Hosts}
Cluster Health Index = —-------------------------------------
                       {Attended Hosts} - {Awaiting Provider}
```

### Utilization Index

Utilization is not the responsibility of breakfix automation, but it is monitored for information. It measures the efficiency of job distribution across healthy GPUs.

```
                    {Utilized Hosts}
Utilization Index = —---------------
                    {Healthy Hosts}
```

### Yield Index

The yield index measures the value realized from the cluster. The denominator is the number of all GPU hosts, regardless of why some are excluded from the other calculations.

```
              {Utilized Hosts}
Yield index = —---------------
                {GPU Hosts}
```

## Recidivism

Recidivist detection is provided by the recidivism module as `recidivism.is_recidivist`. See [its README](../recidivism/README.md).
