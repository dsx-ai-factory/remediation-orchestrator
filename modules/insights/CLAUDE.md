# Insights Module

## Inventory Host Status Mapping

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

## Host Determination Deduplication

`determineAllHosts` (in `host_determination.go`) is the single entry point for all sources. It indexes Slurm nodes and inventory host summaries separately, then iterates broken node history last — only for hostnames not already covered by either index. This prevents a host that appears in both the broken history and a live source (Slurm or the inventory) from producing duplicate `HostDetermination` entries. Never call `determineOneHost` or `determineOneSummaryHost` outside of `determineAllHosts`.
