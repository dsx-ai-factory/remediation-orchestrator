# BCM simulator

This command runs a local simulator for the subset of the BCM JSON-RPC API
used by Remediation Orchestrator. It is intended for local development and examples; it is not
a replacement for BCM.

Start the simulator:

```bash
bazel run //integration/sim/bcmsim/cmd/bcmsim
```

It listens on `127.0.0.1:8090` by default. Check that it is ready with:

```bash
curl http://127.0.0.1:8090/healthz
```

Point a local Remediation Orchestrator BCM module at it with:

```toml
[modules.bcm_example]
url = "http://127.0.0.1:8090"
```

The simulator starts with example compute nodes named `node0000` through
`node0009`, plus `new-node-01`. It also includes `worker-1` through `worker-4`
in the `DOWN` state for use with MiniSlurm; a BCM power-on request transitions
those nodes to `UP`. Run the command with `--help` to see how to override the
listen address.
