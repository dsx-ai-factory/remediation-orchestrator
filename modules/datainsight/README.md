# datainsight module

<!-- module-catalog:start -->

> **Prerequisites and limitations** — [Module catalog](../../docs/docs/reference/module-catalog.md)
>
> **`datainsight`: Documented setup.** Bounded PostgreSQL-to-Delta snapshots need an operator-managed Databricks destination.
> Prerequisites: Supply Databricks SQL and Zerobus access and review the documented non-atomic snapshot limitations.
>
> Setup guidance does not establish QA validation or production support.

<!-- module-catalog:end -->

This module periodically copies a configured list of PostgreSQL tables to
Databricks Delta tables via the Zerobus REST API. Its snapshot workflow and
schedule are registered only when `zerobus_endpoint`, `databricks_http_path`,
and `databricks_pat` are all set.

The legacy `enabled` field is retained for configuration compatibility but
does not control snapshots: `enabled = false` does not disable them. To stop
future scheduled runs, pause the existing Temporal schedule. Removing registration
settings can delete a managed schedule after successful reconciliation, but does
not cancel runs already started.

# Lakehouse snapshot

## Goals and limitations

The snapshot provides a small full-copy pipeline for making configured Remediation Orchestrator
PostgreSQL tables available as Delta tables. It is intended for bounded data
sets rather than streaming or high-scale replication.

Acknowledged limitations:

- **Bulk full-table copy, not CDC.** Each cycle re-reads the whole PostgreSQL
  table (up to `max_rows`) and TRUNCATE+reingest into Delta. Fine for the small
  tables in scope; not appropriate for high-churn tables.
- **TRUNCATE + reingest is not atomic.** During the sync, queries against a
  Delta table being rebuilt may see no rows or partial data. If ingest fails
  after TRUNCATE, the destination remains empty or partially populated until a
  later successful sync.
- **An empty source does not truncate the destination.** With no source rows,
  no batch is created and the existing Delta rows remain unchanged.
- **Table failures are isolated.** A failed table is logged and skipped so
  later configured tables still run. The activity can therefore complete even
  when one or more tables did not refresh.
- **SQL execution status.** Snapshot operations do not poll Databricks SQL
  statements for completion. Subsequent schema, permission, or ingestion steps
  may proceed while statements are pending or running. Canceled statements are
  not currently reported as errors. The optional smoke test checks SQL completion
  separately.
- **All values JSON-serialised over REST.** Inherent to the Zerobus REST
  surface, this design is intended for small, bounded snapshots rather than
  high-volume ingestion.
- **No backpressure / retries beyond what Temporal provides.** Activity-level
  retry policy is in `module.go`.

## Architecture

```
PostgreSQL (Remediation Orchestrator DB)    Databricks
──────────────────────────────────────    ──────────
public.example_nodes        ─ snapshot ─> {catalog}.{schema}.example_nodes
public.example_events       ─ snapshot ─> {catalog}.{schema}.example_events
…                                         (one Delta table per configured target)
```

The diagram uses illustrative table names. Configure only tables that exist
in the PostgreSQL database for your deployment.

A Temporal **schedule** fires once a day, starting a Temporal **workflow**
that calls a single **activity**. The workflow is intentionally thin
(determinism rules) and all I/O lives in the activity:

1. Build a `schemaManager` (Databricks SQL — DDL) and `zerobusRESTClient`
   (Zerobus REST — ingest).
2. For each target in `mod.cfg.SnapshotTargets`: `SELECT * FROM public.<table>`,
   format values via `types.go`'s `formatValue`, ensure the matching Delta
   table/columns exist, TRUNCATE if it already existed, and ingest.
3. Per-table errors are logged and skipped so one bad table doesn't fail the
   whole cycle.

Schedule cadence + timezone live as code constants in `module.go` (changing a
Temporal schedule requires a redeploy regardless of TOML).

## How to add a table

Add a target to the deployment's `modules.datainsight` configuration:

The examples below use illustrative table and column names. Choose existing
PostgreSQL tables from the modules enabled in your deployment.

```toml
[[modules.datainsight.snapshot_tables]]
table = "example_nodes"
max_rows = 10000           # optional; omitted or 0 uses 10000
order_by = ""              # optional; empty = no ORDER BY

[[modules.datainsight.snapshot_tables]]
table = "example_events"
order_by = "created_at DESC"
```

The next scheduled tick uses the configured list. `max_rows` is applied per
table; both an omitted value and an explicit `0` use the 10,000-row default.
Positive values cap the number of rows. Negative values retain the legacy
unlimited behavior (no SQL `LIMIT`), which can read and export the entire table;
use a positive bound for normal operation. For the operator smoke helper, use
positive bounds and review the target-validation limitation below before a live run.

## Picking an `order_by`

`order_by` is spliced into the snapshot query. Bad values (functions,
punctuation, etc.) fail Remediation Orchestrator startup with a config-validation error, so
typos can't ship.

The contributor adding a table is responsible for picking a column that
doesn't trigger a full table scan. **If you're not sure, run your
`SELECT … ORDER BY … LIMIT …` against PostgreSQL with `EXPLAIN ANALYZE` and
confirm it uses an index.**

## What is Zerobus?

Zerobus Ingest is an always-on, serverless Databricks endpoint for writing
records to Unity Catalog Delta tables. This module uses its REST interface for
row ingestion, which does not require starting a SQL warehouse. Table discovery
and schema changes use the Databricks SQL Statement Execution API, so a SQL
warehouse is still required for `DESCRIBE`, `CREATE`, `ALTER`, and `TRUNCATE`.

## Type handling

PostgreSQL types map to proper Delta types (BIGINT, TIMESTAMP, BOOLEAN, …) at
`CREATE TABLE` time, and values are encoded for the Zerobus wire format
(time → epoch microseconds, JSONB → JSON string, etc.). See `types.go` and
`types_test.go` for the full mapping and edge cases.

## TOML config

```toml
[modules.datainsight]

# The workflow and schedule are registered only when zerobus_endpoint,
# databricks_http_path, and databricks_pat are all set.
zerobus_endpoint = "https://<workspace-id>.zerobus.<region>.cloud.databricks.com"

databricks_workspace_url = "https://<workspace>.cloud.databricks.com"
databricks_workspace_id  = "<workspace-id>"
databricks_catalog       = "<catalog>"
databricks_schema        = "<schema>"

# OAuth (for Zerobus ingest)
databricks_client_id     = "<service-principal-client-id>"
databricks_client_secret = "{env:DATABRICKS_CLIENT_SECRET}"

# PAT (for DDL via SQL Statement Execution API)
databricks_http_path     = "/sql/1.0/warehouses/<warehouse-id>"
databricks_pat           = "{env:DATABRICKS_PAT}"
```

### Finding the Databricks values

| Field | Where to get it |
|---|---|
| `databricks_workspace_url` | The workspace URL shown in your browser, excluding any path and the `o=<workspace-id>` query parameter. |
| `databricks_workspace_id` | The numeric `o=` value in the workspace URL, or the workspace details page. |
| `databricks_catalog` / `databricks_schema` | Select or create a destination in Catalog Explorer. |
| `databricks_http_path` | Open **SQL Warehouses**, select the warehouse, and copy **Connection details → HTTP path**. |
| `databricks_pat` | Open your user settings, then **Developer → Access tokens**. Your administrator must allow PAT creation. |
| `zerobus_endpoint` | Combine the workspace ID and workspace region as `https://<workspace-id>.zerobus.<region>.cloud.databricks.com`. |
| `databricks_client_id` / `databricks_client_secret` | OAuth credentials for a service principal with access to the destination catalog, schema, and tables. Obtain these from your Databricks administrator. |

Obtain workspace, warehouse, catalog, schema, OAuth, and PAT values through
your Databricks administrator and the vendor's documented configuration
flows. Keep credentials in the deployment's secret provider rather than in a
checked-in TOML file.

## Operational notes

- **Log lines start with `lakehouse sync:`** — grep for `finished` to count
  completed runs, `table failed` to find errors.
- **Temporal UI**: workflow IDs are `schedule_lakehouse_sync-<tick>Z`;
  schedule ID is `schedule_lakehouse_sync`. Use "Trigger Immediately" for
  ad-hoc runs.
- **Dropping a Delta table** interrupts reads. A configured target with source
  rows is recreated by a subsequent successful snapshot. An empty source or
  failed snapshot does not guarantee recreation.

## Live snapshot check

`snapshot_smoke_test.sh` is an optional operator-run check for the configured
lakehouse snapshot schedule. It is dry-run by default: it reads the local TOML
structurally, prints the destination and parsed snapshot table list,
and stops without contacting Temporal, PostgreSQL, or Databricks. An explicit
`--config` path is required; there is no bundled deployment configuration.

Run the dry-run through Bazel:

```bash
bazel run //modules/datainsight:snapshot_smoke_test -- \
  --config /path/to/config.toml
```

The script can also be run directly from a source checkout:

```bash
modules/datainsight/snapshot_smoke_test.sh --config /path/to/config.toml
```

Python 3.11 or newer is required in every mode to parse TOML. A live run also
requires the Temporal CLI, `psql`, `curl`, an already configured snapshot
schedule, and `DATABRICKS_PAT` in the environment.
Set `PGHOST`, `PGPORT`, `PGDATABASE`, and `PGUSER` (plus the deployment's
normal libpq credential mechanism) so `psql` reaches the same Remediation Orchestrator source
database used by the schedule; the helper cannot infer that association from
the Temporal address. The helper never reads the PAT from TOML. After
reviewing the dry-run output, repeat the command with
`--execute --acknowledge <catalog>.<schema>`; omit `--yes` to require an
interactive final confirmation. Add `--idempotency` only when intentionally
running the complete schedule twice.

This check reduces accidental execution risk, but it cannot make a live run
safe by itself. In particular:

- A trigger runs **every configured snapshot table**. `--idempotency` repeats
  that whole operation; it is not a single-table check.
- An invalid later target can leave a partial check list: the helper can report
  a parsing error but continue with previously parsed targets. Treat any parsing
  error or mismatch between the output and configured tables as a stop condition;
  a trigger still runs the complete schedule.
- A loopback Temporal address might be a tunnel to another environment. The
  acknowledgement and confirmation cannot prove what is behind that address.
- The activity logs and suppresses individual table failures, so a successful
  workflow result does not prove that every table refreshed.
- Equal row counts do not prove content equality, freshness, or that a refresh
  occurred.
- An empty PostgreSQL source intentionally leaves existing destination rows
  unchanged.
- Concurrent PostgreSQL writes can skew the source and destination counts used
  by this point-in-time check.
- Databricks SQL count queries can start a paid SQL warehouse.
- Environment-provided credentials can be observed by sufficiently privileged
  local processes even though the helper removes the PAT from unrelated child
  environments and does not print or persist it.

## Tests

Run the hermetic module tests with Bazel:

```bash
bazel test //modules/datainsight/...
```

These hermetic tests do not validate live Databricks credentials or network
access. Validate those in the deployment environment before enabling the
snapshot workflow and schedule.
