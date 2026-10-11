<a id="maestro"></a>

# Remediation Orchestrator

Remediation Orchestrator is NVIDIA's repair, remediation, and maintenance engine for GPU
infrastructure. It runs the automation that starts when a node is marked faulty
or flagged for maintenance: diagnose the issue, take a remediation step, and
either return the node to service or hand it off through a ticket.

**Status:** Remediation Orchestrator is in private preview. This repository is a generated
evaluation snapshot governed by the [NVIDIA Software and Model Evaluation
License](LICENSE). Changes made here are replaced by the next projection from
the primary Remediation Orchestrator source tree. See [Contributing](#contributing) for the
current feedback process. This preview supports evaluation of the included
runtime and integrations; it is not a production distribution.

## Table of contents

- [Why Remediation Orchestrator exists](#why-maestro-exists)
- [Prerequisites](#prerequisites)
- [Local quickstart](#local-quickstart)
- [Usage](#usage)
- [How it works](#how-it-works)
- [Deployment model](#deployment-model)
- [Module catalog](#module-catalog)
- [CLI](#cli)
- [Releases and governance](#releases-and-governance)
- [Contributing](#contributing)
- [Security](#security)
- [License](#license)
- [Reporting issues](#reporting-issues)

<a id="why-maestro-exists"></a>

## Why Remediation Orchestrator exists

A repair task can span opening a ticket, running diagnostics, taking a node out
of service, waiting for a technician, and resuming after the repair. Remediation Orchestrator
lets you express that sequence as a script.

Go modules handle integration with schedulers, ticketing systems, cloud APIs,
and hardware management tools. Short Starlark scripts compose those modules
into workflows. Temporal provides durable execution so that automation can
wait for external systems or people and recover after a service restart.

For more detail, see the [architecture overview](docs/docs/concepts/architecture.mdx),
[authorization guide](docs/docs/guides/authorization.md),
[secrets management guide](docs/docs/guides/secrets-management.md), and
[documentation sources](docs/). [Agent guidance](AGENTS.md) covers automated
assistance with this evaluation snapshot.

## Prerequisites

- Bazelisk, which selects the Bazel version pinned in `.bazelversion`. Bazel
  downloads the Go toolchain specified by the repository.
- Docker with Compose support for local PostgreSQL, Temporal, Grafana, and
  RustFS services.
- Git to clone the repository.

## Local quickstart

Clone the repository and start PostgreSQL, Temporal, Grafana, and RustFS:

```sh
git clone https://github.com/dsx-ai-factory/remediation-orchestrator.git
cd remediation-orchestrator
docker compose up -d
```

Build the production frontend, then start Remediation Orchestrator with the
credential-free local example:

```sh
bazelisk build //internal/staticfiles:frontend

MAESTRO_STATIC_DIR="$(bazelisk info bazel-bin)/internal/staticfiles" \
MAESTRO_CONFIG_FILE=config_files/examples/local_demo.toml \
MAESTRO_FRONTEND_DEV_SERVER_PORT=0 \
bazelisk run //cmd/maestro -- \
  --load-scripts-from-folder=examples/starlark/local_demo
```

The first start builds Remediation Orchestrator and applies its database migrations. When the
service reports that it is listening on port 6787, check its status and submit
a simulated GCP maintenance workflow from another terminal:

```sh
curl --fail http://localhost:6787/status

curl --fail-with-body -X POST \
  http://localhost:6787/api/v1/script/maintenance.star/run_maintenance_demo \
  -H 'Content-Type: application/json' \
  -d '{"instance":"gcp-demo-01","zone":"us-central1-a","reason":"scheduled validation"}'
```

The request returns a workflow ID. Open the [Temporal UI](http://localhost:8080)
to watch the workflow complete and inspect its activity history and logs. The
[Remediation Orchestrator UI](http://localhost:6787) provides access to scripts and workflows,
and [Grafana](http://localhost:3000) provides local observability. This example
performs no cloud mutations and requires no GCP credentials.

Stop Remediation Orchestrator with `Ctrl-C`, then stop its dependencies:

```sh
docker compose down
```

The workflows under `examples/starlark/breakfix` are included as a reference,
but their MiniSlurm, BCM simulator, and LLM fixtures are not part of this narrow
evaluation snapshot. Use `local_demo` for an end-to-end local smoke test.

To build without starting the service, or run the repository's tests:

```sh
bazelisk build //cmd/maestro
bazelisk test -- //... -//docs:docusaurus_test
```

The documentation build test is currently excluded from the snapshot's CI.

To build the container image (including production frontend assets):

```sh
bazelisk build //cmd/maestro:maestro.image
```

To load it into a running Docker daemon as `maestro:latest`:

```sh
bazelisk run //cmd/maestro:maestro.image.local_load
```

The image uses Ubuntu 24.04 with public, locked APT packages. Linux CGO
cross-compilers are configured for builds on macOS as well as Linux.
Build `//cmd/maestro:maestro.image.index` to produce both AMD64 and ARM64 images.

## Usage

A Remediation Orchestrator script defines a Starlark function and registers it as a workflow.
For example, this workflow runs a diagnostic command on a target node and
returns its output:

```starlark
def run_diagnostic_command(node_id):
    """Run a diagnostic command on a node.

    Args:
        node_id: string, Node ID to run the command on.

    Returns:
        dict, Diagnostic command output.
    """
    result = command.execute(node_id, "nvidia-smi", timeout = "2m")
    return {"command_output": result.stdout}

register_workflow(run_diagnostic_command)
```

This example requires the `command` module and a configured executor with
access to the target node. To use it, save it as `diagnostic.star` in your script
folder, configure the required modules and credentials, and start Remediation Orchestrator with
that configuration and folder. The credential-free quickstart configuration
does not enable remote command execution.

Once loaded, invoke it with a node ID from your deployment:

```sh
curl --fail-with-body -X POST \
  http://localhost:6787/api/v1/script/diagnostic.star/run_diagnostic_command \
  -H 'Content-Type: application/json' \
  -d '{"node_id":"node-0123"}'
```

The `Args` and `Returns` docstring sections describe the workflow's input and
output types. Remediation Orchestrator uses them to validate request arguments and the return
value. See the [scripting guide](docs/docs/guides/script-development.md) for
supported types and workflow registration options.

## How it works

An HTTP request starts a registered Starlark workflow. The script expresses
the business logic; Go modules perform reusable operations; Temporal records
execution history and coordinates durable work.

- **Scripts** describe what to check, which actions to take, and in what order.
  Starlark uses Python-like syntax with deterministic execution.
- **Workflows** expose entrypoints through `register_workflow(function)` at
  `POST /api/v1/script/{scriptName}/{functionName}`. Use
  `temporal.schedule(...)` for scheduled work; see the
  [scheduling example](docs/docs/guides/script-development.md#cron-schedules).
- **Modules** expose Go implementations to Starlark and handle external APIs,
  authentication, retries, and telemetry.

After an interruption, Temporal replays recorded workflow history to restore
progress. This supports long-running repair workflows that wait for a ticket
or a human action before continuing. See
[Starlark and Temporal](docs/docs/concepts/starlark-temporal.md) for execution
details.

Scripts can share functions and values with `load()`. Dependency versions are
pinned when the importing script is uploaded, and circular dependencies are
rejected during validation. Updating an imported script does not change the
versions used by an existing root script; upload the root script again to
adopt the updated dependencies. Older script versions without pinned
dependencies retain latest-version lookup.

[Blue-green script deployment](internal/scriptworkflow/blue-green.md) routes
new executions between root script versions. Each root version uses its own
pinned dependency versions.

[Circuit breakers](docs/docs/ops/circuit-breakers.md) limit workflow starts
within a configured interval, with automatic or manual reset. They can prevent
an automation from sending too many nodes into repair at once.

Workflow queries use
`GET /api/v1/script/{scriptName}/{functionName}/workflow/query` with workflow
and run identifiers. See the scripting guide for query configuration and
request parameters.

## Deployment model

Remediation Orchestrator supports automation for both infrastructure operators and workload
owners. Each can deploy and manage its own instance:

- **Infrastructure operators** can drain faulty nodes, diagnose and remediate
  problems, coordinate hardware repair, and validate nodes before returning
  them to service.
- **Workload owners** can automate actions available to them, such as resetting
  or rebooting nodes and tracking repeated failures.

The workflows and configured integrations determine the role of a deployment.
Configure only the modules your workflows need, with the credentials and
connectivity required by each integration.

## Module catalog

Modules provide building blocks for repair, remediation, and maintenance.
The following groups are a navigation aid, with examples from this snapshot:

| Area | Example modules |
| --- | --- |
| Scripting and workflow primitives | `builtins`, `patterns`, `workflows`, `childworkflows`, `validation` |
| Node and fleet inventory | `noderegistry`, `nautobot`, `teleport` |
| Remote execution and infrastructure | `command`, `ssh`, `redfish`, `enroot`, `kubernetes`, `gcp`, `oci` |
| Scheduler and cluster management | `slurm`, `bcm` |
| Observability and data | `grafana`, `metrics`, `history`, `monitor`, `analysis`, `signalstore` |
| Storage and data transfer | `artifacts`, `archive`, `objectstore`, `filetransfer`, `kv` |
| Ticketing and messaging | `atlassian`, `slack`, `messaging`, `mqtt`, `http` |
| Fleet reliability | `recidivism`, `providerrecidivism`, `claim` |
| Diagnosis support | `agent`, `llm`, `nico` |

This snapshot includes the following modules:

`agent`, `analysis`, `archive`, `artifacts`, `atlassian`, `bcm`, `builtins`, `causalgraph`, `childworkflows`, `claim`, `command`, `cycletracker`, `domains`, `enroot`, `example`, `featureflags`, `filetransfer`, `gcp`, `globals`, `grafana`, `healthmonitor`, `history`, `http`, `kubernetes`, `kv`, `lakehouse`, `llm`, `maestro`, `messaging`, `metrics`, `modelrec`, `monitor`, `mqtt`, `nautobot`, `nico`, `noderegistry`, `objectstore`, `oci`, `patterns`, `providerrecidivism`, `recidivism`, `redfish`, `signalstore`, `slack`, `slurm`, `ssh`, `stringutils`, `teleport`, `temporal`, `truant`, `validation`, `workflows`

A module is included only after its source, dependencies, and external
interfaces are suitable for the public projection. Inclusion does not enable
a module automatically; integrations may require additional configuration,
credentials, or services. Documentation coverage varies by module.

Two starting points for exploring the module interfaces:

- [Agent](modules/agent/README.md) runs an investigation using a prompt,
  predefined outcomes, and tools supplied by the script. It returns a choice
  and description that a repair workflow can act on. It requires a configured
  [LLM module](modules/llm/README.md).
- [Node registry](modules/noderegistry/README.md) maps node identifiers across
  systems, such as scheduler names, serial numbers, IP addresses, and cloud
  provider IDs. Inventory can be collected through a deployed script,
  Kubernetes, or Nautobot.

## CLI

`maestroctl scripts` manages script bundles for a Remediation Orchestrator deployment. Build it
or inspect the available commands with:

```sh
bazelisk build //cmd/maestroctl
bazelisk run //cmd/maestroctl -- scripts --help
```

| Command | Purpose |
| --- | --- |
| `maestroctl scripts validate` | Validate script bundles and print their digests. |
| `maestroctl scripts plan` | Compare a script bundle with a tenant without deploying it. |
| `maestroctl scripts deploy` | Plan and atomically deploy a script bundle. |
| `maestroctl scripts detach` | Detach a tenant from release management while retaining its active scripts as legacy scripts. |

Use each subcommand's `--help` output for its required flags. See the
[script deployment guide](docs/docs/guides/deploying-scripts.md) for more on
deploying scripts.

## Releases and governance

This preview is delivered as generated snapshots.
[GOVERNANCE.md](GOVERNANCE.md) describes the intended decision process,
maintainer roles, and release policy for a future public release. That model
targets Semantic Versioning and at least one scheduled minor release per
quarter, with patch and security releases as needed. The cadence is a planning
target, not a delivery or support commitment.

## Contributing

This project is currently not accepting contributions.

See [CONTRIBUTING.md](CONTRIBUTING.md) for the private-preview feedback process.
Issues and pull requests may communicate proposed changes, but pull requests
cannot be merged directly into this generated repository. Accepted proposals
are independently implemented in the primary source repository and may appear
in a later snapshot.

All participation is governed by the [Code of Conduct](CODE_OF_CONDUCT.md).

## Security

Follow [SECURITY.md](SECURITY.md) to report vulnerabilities privately. Do not
file public issues for security reports.

## License

This proprietary evaluation snapshot is governed by the
[NVIDIA Software and Model Evaluation License](LICENSE). NVIDIA-authored source
uses `LicenseRef-NvidiaProprietary`. This is not an open-source release of Remediation Orchestrator.
Bundled third-party software retains its respective license:

| Component | License | License text |
| --- | --- | --- |
| google/starlark-go | BSD-3-Clause | [Starlark license](third_party/starlark-go/LICENSE) |
| uiw react-codemirror themes | MIT | [Theme license](internal/staticfiles/themes/LICENSE.txt) |
| clsx | MIT | [clsx license](internal/staticfiles/third_party/clsx.LICENSE.txt) |

See [Third-Party Notices](THIRD_PARTY_NOTICES.txt) for the complete bundled-source
license texts and [the third-party inventory](third_party/README.md) for source
locations and upstream-derived patches. Packages referenced only by dependency
manifests are outside this bundled-source inventory.

## Reporting issues

For general usage or evaluation questions, use
[GitHub Discussions](https://github.com/dsx-ai-factory/remediation-orchestrator/discussions).
Existing maintainers review questions and moderate Discussions under the
[Code of Conduct](CODE_OF_CONDUCT.md).

Report bugs, feature requests, and documentation defects or requests through
[GitHub issues](https://github.com/dsx-ai-factory/remediation-orchestrator/issues).
For bugs, include reproduction steps, expected and actual behavior, and the
output of `./print_env.sh`.
