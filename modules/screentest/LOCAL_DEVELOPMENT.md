# Screen Test Local Development

Unavailable for public use. These contributor instructions assume existing
operator-provided validators, tools, and services; they do not supply a complete
public screening setup. See the [Fern module reference](https://github.com/dsx-ai-factory/remediation-orchestrator/blob/main/fern/pages/reference/starlark/catalog.mdx#screentest)
for the effective lifecycle and prerequisites.

Use a local Remediation Orchestrator instance to develop validators and inspect
Screen Test workflows and reports. Inventory seeding and report-result ingestion
are separate steps: the public startup flags do not generate rich Screen Test
reports.

## Prerequisites

- Docker with Compose and Bazelisk (or the repository's pinned Bazel version).
- Follow the [local quickstart](../../README.md#local-quickstart) to build the
  frontend and verify the service dependencies.
- Run commands below from the Remediation Orchestrator repository root
  (`remediation-orchestrator/` in the enclosing source checkout).
- Prepare `config_files/local_config.toml` using the
  [configuration guide](../../config/README.md). The quickstart's `local_demo.toml`
  does not enable Screen Test. Configure `screentest`, `noderegistry`, and
  `screentest_results`, plus a topology provider. For Slurm-backed local inventory,
  configure `slurm` and its dependencies: `history`, `command`, `ssh`, and `metrics`;
  SSH also requires `featureflags`. Supply module settings appropriate to your
  local services and keep Slurm synchronization disabled for static seeded nodes.
  The [Screen Test constructor](init.go), [Slurm configuration](../slurm/config.go),
  and [SSH constructor](../ssh/init.go) define these dependencies. The runtime can
  alternatively use a configured Nautobot topology provider; the onboarding
  dependency list currently requires Slurm.
- Use a disposable local database for population flags, which replace seed data.

## Quick Start

### 1. Start Docker services

```bash
docker compose up -d
bazel build //sdk/staticfiles:frontend
```

<a id="2-start-maestro-with-seed-flags"></a>

### 2. Start Remediation Orchestrator and seed inventory

After configuring the modules above, start the public executable with optional
Slurm inventory and history population:

```bash
MAESTRO_STATIC_DIR="$(bazel info bazel-bin)/sdk/staticfiles" \
MAESTRO_CONFIG_FILE=config_files/local_config.toml \
MAESTRO_FRONTEND_DEV_SERVER_PORT=0 \
bazel run //cmd/maestro -- \
  --populate-slurm-db --populate-history-db --sync-slurm-to-noderegistry
```

The [population flags](../../config/config.go) and
[startup implementation](../../cmd/maestro/app/app.go) populate inventory/history;
they do not create Screen Test result summaries or failure analyses. See
[population options](../../LOCAL_DEVELOPMENT.md#populate-your-local-databases) for
node counts and topology choices. Inspect the populated hostnames in the Slurm
page rather than assuming a particular node naming pattern.

### 3. Run a validator and view reports

Follow [Authoring a New Screentest](README.md#authoring-a-new-screentest) to upload
the skeleton, select local nodes, preview the phases, and start the workflow.
The skeleton demonstrates orchestration and `ValidatorResult`; it does not run
hardware tests or emit rich parsed SNST/MNST results.

To exercise detailed report rendering, use your own validator to store compatible
[Screen Test result payloads](../../validation/schemas/README.md) through the
[results module](results/module.go). The [fixture generator](results/seed.go)
and its tests are developer references, not an installed public seeding command.

Once runs exist, find their workflow IDs in the Screen Test list, or inspect your
local database:

```sql
SELECT workflow_id FROM screentest_runs ORDER BY created_at DESC;
```

Open `http://localhost:6787/screen-test/report/<workflow-id>?tenant=default` for
the selected run. The rendered sections depend on stored results: single-node
results populate node-by-test matrices, multi-node results populate group
sections, and failed results provide failure details. [PRISM](PRISM.md) analysis
requires its own configuration and inputs.

<a id="restarting-maestro"></a>

## Restarting Remediation Orchestrator

On ordinary restarts, omit population flags to preserve your local data:

```bash
MAESTRO_STATIC_DIR="$(bazel info bazel-bin)/sdk/staticfiles" \
MAESTRO_CONFIG_FILE=config_files/local_config.toml \
MAESTRO_FRONTEND_DEV_SERVER_PORT=0 \
bazel run //cmd/maestro
```

Only repeat the population step when you intend to replace disposable seed data.

## Inputs for useful reports

| Input | Purpose |
| --- | --- |
| Slurm inventory and node registry | Select and group nodes for orchestration. |
| Node history | Inspect inventory history and supported historical views. |
| Screen Test runs and results | Render SNST/MNST sections, pass/fail states, and per-test details. |
| Parsed failures and PRISM analysis | Render classification chips and recommendations when enabled. |

An orchestration may create multiple child runs, each with its own `run_id`.
Preserve the parent/child relationships when constructing fixtures; inventory
population alone does not create them.

## Useful URLs

| URL | Description |
| --- | --- |
| http://localhost:6787/screen-test?tenant=default | Screen Test list |
| http://localhost:6787/screen-test/test-results?tenant=default | Test Results page |
| http://localhost:6787/metrics | Prometheus metrics; see [METRICS.md](METRICS.md) |
| http://localhost:9001 | RustFS console |
| http://localhost:3000 | Grafana |
| http://localhost:8080 | Temporal UI |

Use the credentials configured for your local services in
[docker-compose.yml](../../docker-compose.yml); do not copy deployment credentials
into documentation or fixtures.
