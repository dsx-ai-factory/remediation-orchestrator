# MCS quick start

MCS (Remediation Orchestrator Cluster Simulator) runs a small, stateful cluster
behind an SSH endpoint. Use it to exercise break/fix commands without a Slurm
cluster or physical GPUs.

This example starts one simulated GPU node with a recoverable fault. You will
observe the fault, repair it, validate the node, and return it to service.

## Prerequisites

- Git
- [Bazelisk](https://github.com/bazelbuild/bazelisk)
- An OpenSSH client

Clone the public repository and enter it:

```sh
git clone https://github.com/dsx-ai-factory/remediation-orchestrator.git
cd remediation-orchestrator
```

## Start MCS

Run the bundled example from the repository root:

```sh
bazelisk run //mcs/examples/quickstart -- \
  --config mcs/examples/quickstart/cluster.toml \
  --port 2222
```

MCS listens only on `127.0.0.1`. Leave this terminal running while you use a
second terminal for the remaining commands.

## Inspect and repair the node

The example uses the local-only username and password `mcs`. Each SSH command
asks for the password and may display a host-key warning because MCS generates
an ephemeral host key each time it starts.

Set a helper so the commands stay short:

```sh
mcs_ssh() {
  MAESTRO_TARGET_NODE=gpu-node-01 ssh \
    -o StrictHostKeyChecking=no \
    -o UserKnownHostsFile=/dev/null \
    -o SendEnv=MAESTRO_TARGET_NODE \
    -p 2222 \
    mcs@127.0.0.1 \
    "$@"
}
```

Confirm that the node is drained and the simulated diagnostic fails:

```sh
mcs_ssh 'scontrol show node gpu-node-01 --json'
mcs_ssh 'dcgmi diag'
```

The initial diagnostic exits with status `1`. While this scenario is active,
commands with no simulator handler fail with status `127` instead of silently
succeeding.

Repair, validate, and resume the node. MCS keeps the simulated state between
SSH sessions:

```sh
mcs_ssh 'nvidia-smi --gpu-reset'
mcs_ssh 'dcgmi diag'
mcs_ssh 'scontrol update NodeName=gpu-node-01 State=RESUME'
```

Verify that the diagnostic now passes and the node is idle:

```sh
mcs_ssh 'dcgmi diag'
mcs_ssh 'scontrol show node gpu-node-01 --json'
```

Press `Ctrl-C` in the MCS terminal to stop the simulator.

## Customize the simulation

The example has two inputs:

- [`cluster.toml`](examples/quickstart/cluster.toml) defines nodes and assigns a
  scenario to a node.
- [`scenario.toml`](examples/quickstart/scenario.toml) defines the initial
  fault, recognized commands, state transitions, and their effects.

Copy both files, point the cluster's `[[fault]].scenario` at your scenario, and
start MCS with the copied cluster config. Scenario paths are resolved relative
to the cluster config file.

The example runner is intentionally local and minimal. It demonstrates the
same MCS engine, renderers, and SSH bridge that an integration can embed, but
it is not a production SSH server.
