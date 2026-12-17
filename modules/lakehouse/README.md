# Lakehouse Module

The lakehouse module replicates the orchestrator's PostgreSQL tables into Databricks Delta in near real time
with change data capture (CDC) and exposes deduplicated current-state views.

## Operating the pipeline

The pipeline is operated in two ways. Both run the same code and keep the same guards.

- HTTP routes under `/lakehouse/cdc/`: `start`, `stop`, `status`, `prepare-source`, `clean-source` and `repair`.
- Script functions `lakehouse.cdc_*`, for workflow scripts that run in the same process.

## Script functions

The functions exist only when `cdc_script_api_enabled` is set beside `cdc_enabled`. The switch is off by default.
With the switch off the module exposes nothing to scripts, and a script that calls `lakehouse.cdc_status()` fails at
that call.

Each function runs as one activity. The module keeps every credential; a script receives results only. A mutating
function runs at most once per call and is never retried. A refusal is not an error: the result carries the reason
in `refused` (in `reason` for `cdc_drop_slot_remnant`), and nothing was changed.

### Reads

| Function | What it returns |
|---|---|
| `cdc_status()` | The states of the manager, stager, applier, prepare-source and clean-source workflows, what each one waits on, the run manifest and the stopped-run record. |
| `cdc_slot()` | The replication slot on the source: present, active, WAL status, positions, retained bytes against the watchdog budget, and whether a manager runs. |
| `cdc_publication_diff(soft=False)` | The configured table list against the source publication and the raw Delta tables: unpublished tables, missing raw tables, missing columns, type mismatches. With `soft=True` a failed read returns `{error}` instead of raising. |
| `cdc_freshness()` | The highest committed source position in each raw table against the source's current WAL position, after a credential probe, and the bytes staged in the change log and not applied yet. |
| `cdc_parity(tables=[])` | Row counts of source tables against their deduplicated views. An empty list means every configured table. Meaningful when the pipeline is quiescent. |
| `cdc_compaction_status(schema="")` | The history compaction's state for a Delta schema, read from the compaction job's state table named by `cdc_compaction_state_table`. |
| `cdc_credential_status()` | Days left on the module's Databricks credentials. Nothing is rotated and no credential value is returned. |

### Mutating

| Function | What it does | What it refuses |
|---|---|---|
| `cdc_prepare_source()` | Starts the prepare-source workflow: publication and replica identity. | Any pipeline workflow running. An existing run: a manifest or a slot. |
| `cdc_start()` | Starts the manager without looking at the state first. With no usable manifest it bootstraps, which truncates the raw tables and seeds again. On an intact manifest and slot it continues that run. | Nothing beyond `cdc_enabled`. A manager that already runs is reported, not restarted. |
| `cdc_resume()` | Starts the manager only on a run it will continue. Nothing is truncated and no slot is created or dropped. | A missing manifest, a pending repair, a missing slot, a lost slot, a run with neither a complete seed nor a consistent point, and a manager whose state could not be read. The refusal says what a start would do instead. |
| `cdc_stop()` | Full teardown: cancels the consumers and the manager, waits until they stopped, drops the slot and removes the manifest. Idempotent. | Nothing beyond `cdc_enabled`. |
| `cdc_repair()` | Starts the slot-loss repair for the run the manager stopped. | `cdc_repair_enabled` off, no stopped-run record, an existing run manifest, a manager or a repair running. |
| `cdc_drop_slot_remnant()` | Drops the configured slot when PostgreSQL reports its WAL lost, or when nothing attends it. | A slot a walsender holds, a running manager or stager, and workflow states that could not be read. |
| `cdc_ensure_raw_table(table)` | Creates the raw Delta table for one configured source table, or adds the source columns it misses. | A table that is not in the deployment's CDC table list. |

The full result shape of every function is in its docstring in `cdc/starlark.go`.

## Settings for the script functions

| Setting | Meaning |
|---|---|
| `cdc_script_api_enabled` | Opens the `lakehouse.cdc_*` functions to workflow scripts. Needs `cdc_enabled`. Off by default. |
| `cdc_compaction_state_table` | The fully qualified Delta table the history compaction job keeps its state in. Empty means `cdc_compaction_status` reports `NOT_CONFIGURED`. |
| `databricks_client_secret_expires_at` | The service principal secret's expiry, as RFC 3339 or `YYYY-MM-DD`. No workspace API exposes it, so the deployment states it. |
| `databricks_pat_expires_at` | The token's expiry, used where the token API may not be called. |

## Metrics

The pipeline exports six health metrics through the process meter provider, as the other modules do. Each series
carries the `datacenter_name` and `tenant` attributes. They are recorded whenever `cdc_enabled` is on. None of them
depends on `cdc_script_api_enabled`, and nothing is recorded from workflow code.

| Metric | Type | Recorded by | Meaning |
|---|---|---|---|
| `maestro_lakehouse_cdc_probe_total` | counter, label `result` | the manager's probe, every watch interval | `healthy`, `bootstrapping`, `seeding` or `slot_lost`. A healthy pipeline increments `healthy` on every tick. |
| `maestro_lakehouse_cdc_activity_restarts_total` | counter, label `activity` | the start of the `seed`, `stager` and `applier` activities | One for every attempt after the first. |
| `maestro_lakehouse_cdc_slot_retained_bytes` | gauge | the watchdog tick | The WAL the replication slot holds on the source. Recorded only while the slot exists. |
| `maestro_lakehouse_cdc_slot_budget_bytes` | gauge | the watchdog tick | The configured size at which the watchdog drops the slot. Zero means no budget. |
| `maestro_lakehouse_cdc_applier_lag_seconds` | gauge | the applier, once per change-log segment | The age of the source commit of the oldest transaction the segment writes, sampled before the write. |
| `maestro_lakehouse_cdc_views_pass_total` | counter, label `result` | the views pass | `ok` or `error`. The manager repeats a failed pass until it succeeds. |

Each gauge has a companion timestamp series, so a rule can tell a stale value from a fresh one. Its name is
`<name>_last_updated_timestamp`, and the Prometheus exporter appends `_seconds` unless the name already contains the unit.

What a rule can watch:

- A stopped or stuck pipeline: `maestro_lakehouse_cdc_probe_total{result="healthy"}` no longer increases. A manager
  that has ended records nothing, so the rule must treat a missing series as firing where the pipeline is expected.
- A lost slot: `maestro_lakehouse_cdc_probe_total{result="slot_lost"}` increases.
- WAL retention: the retained bytes divided by the budget. The watchdog drops the slot at the budget, so a rule
  should fire well before it.
- Stale Delta tables: `maestro_lakehouse_cdc_applier_lag_seconds` stays high. The value grows while the applier
  retries the same segment, and it is not updated while no change arrives.
- Restart churn: `maestro_lakehouse_cdc_activity_restarts_total` climbs for one activity.
- Views that cannot be built: `maestro_lakehouse_cdc_views_pass_total{result="error"}` increases. Replication
  continues. The pass stops at the first view it cannot build, so that view and the views after it stay as they were.

The lag needs the source commit time, which the stager now writes into each change-log record as `CommitTimeUS`.
A record staged by an earlier build has no commit time. It is applied as before and gives no lag sample.
