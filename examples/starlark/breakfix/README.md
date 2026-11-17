# Example breakfix workflows

These scripts form a runnable, breakfix-style example using NVIDIA Remediation Orchestrator (NRO),
PostgreSQL, Temporal, MiniSlurm, the local BCM simulator, and an
OpenAI-compatible LLM endpoint:

1. `example_entrypoint.star` drains a MiniSlurm worker and records a
   remediation request.
2. `example_poller.star` checks that pending nodes are safely drained and
   starts a child workflow for each one.
3. `example_remediation.star` runs preparation, agent triage, validation, and
   completion-or-escalation states.
4. `example_inventory.star` registers the MiniSlurm controller used for
   `scontrol` commands.

The successful path moves a request from `pending` to `remediating`, asks the
agent to inspect Slurm and BCM, powers on the node through BCM, validates both
systems, and resumes the node in Slurm. If the action is unsafe or validation
fails, the workflow leaves the node drained with `needs_attention`. The
Postgres-backed key-value store holds orchestration metadata; Slurm and BCM
remain the source of truth for node state.

<a id="configure-maestro"></a>
<a id="configure-remediation-orchestrator"></a>

## One-command quickstart

With Docker, Compose, Buildx, and the three LLM environment variables below
configured, run from the repository root:

```sh
bazel run //examples/quickstart
```

This builds and starts the local stack, loads these scripts, waits for inventory,
and submits a remediation request for `worker-1`. Keep the command running to
inspect NRO and Temporal; `Ctrl-C` stops the stack and deletes its disposable
databases. See [Getting Started](../../../docs/docs/getting-started/index.mdx)
for prerequisites, expected results, logs, and troubleshooting. The remaining
instructions describe how to run the components manually.

## Configure NRO

Configure the LLM provider through environment variables so credentials and deployment-specific values are not written to tracked files:

```shell
export LLM_BASE_URL="https://llm.example.com/v1"
export LLM_API_KEY="<your-api-key>"
export LLM_MODEL="<model-id>"
```

Where the env variable names correspond to these values in the TOML file:

```toml
[modules.llm]
base_url = "{env:LLM_BASE_URL}"
api_key = "{env:LLM_API_KEY}"
default_model = "{env:LLM_MODEL}"
```

In the terminal that will run NRO, export the example configuration:

```bash
export MAESTRO_CONFIG_FILE=config_files/examples/workflows.toml
```

The example does not provide an implicit LLM endpoint or model.

The SSH configuration verifies MiniSlurm's host key using
`$HOME/.config/maestro/minislurm_known_hosts`. The launcher writes this dedicated
file through the local Docker connection when it starts. Do not disable
host-key verification or reuse this disposable fixture's credentials remotely.

PostgreSQL, Temporal, and UI authentication use NRO's local defaults. To
see optional configuration flags, run:

```bash
bazel run //cmd/maestro -- -h
```

## Run locally

From the repository root, start NRO's local dependencies:

```bash
docker compose -f docker-compose.yml up -d
```

Build the source-based MiniSlurm development image, then start it in a second
terminal. Its four workers match the default BCM simulator fixture:

```bash
docker buildx build --load --tag minislurm:local \
  --file third_party/slurm/Dockerfile third_party/slurm

bazel run //third_party/slurm/cmd:cmd -- \
  -image=minislurm:local -workers=4 -force \
  -known-hosts-file="$HOME/.config/maestro/minislurm_known_hosts"
```

Wait until the launcher reports readiness before starting NRO. See the
[MiniSlurm guide](../../../third_party/slurm/README.md) for readiness,
secure SSH checks, and cleanup.

Start the BCM simulator in a third terminal:

```bash
bazel run //integration/sim/bcmsim/cmd/bcmsim
```

Set `MINISLURM_SSH_PASSWORD` in the NRO terminal to the password printed by
the local MiniSlurm command. Keep the value in your environment, not in the
tracked TOML configuration.

Start NRO in the terminal where you exported the example configuration:

```bash
MAESTRO_AUTHORIZATION_PROVIDER=none bazel run //cmd/maestro -- \
  --load-scripts-from-folder=examples/starlark/breakfix
```

NRO loads every `.star` file from the example directory into PostgreSQL at
startup. Its inventory and Slurm sync schedules run every 15 seconds. Wait
until `worker-1` appears on the [Slurm nodes page](http://localhost:6787/slurm/nodes),
then submit a remediation request:

```bash
curl --fail-with-body -X POST \
  http://localhost:6787/api/v1/script/example_entrypoint.star/request_remediation \
  -H 'Content-Type: application/json' \
  -d '{"hostname":"worker-1","summary":"health check failed"}'
```

The scheduled poller runs once per minute. To run it immediately:

```bash
curl --fail-with-body -X POST \
  http://localhost:6787/api/v1/script/example_poller.star/poll_remediation_requests \
  -H 'Content-Type: application/json' \
  -d '{}'
```

NRO returns a workflow ID for each request because workflows run
asynchronously. Open [Temporal UI](http://localhost:8080) to see the poller
launch `remediate_node`, the state machine, and the agent child workflow.
Agent iterations and tool calls are also available on the
[agent debug page](http://localhost:6787/system/agents).

When finished, stop MiniSlurm and the BCM simulator with `Ctrl-C`, then stop
the local dependencies:

```bash
docker compose -f docker-compose.yml down
```
