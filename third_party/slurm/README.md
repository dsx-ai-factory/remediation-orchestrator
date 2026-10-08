# MiniSlurm development fixture

MiniSlurm runs a real Slurm controller and up to four workers in Docker. It is
a disposable local fixture for developing and testing workflows, not a
production cluster. No published MiniSlurm image or registry credentials are
needed: build the image from the sources here and pass its local tag to the
launcher. Bazel compiles the Go launcher; Docker Buildx builds the image.

## Build and start

Install Docker with Buildx and start its daemon. Allow at least 8 GiB of memory
and 10 GiB of free disk space. Use native `linux/amd64` or `linux/arm64`;
cross-architecture emulation is slower and is not the CI execution path.
Run these commands from the repository root:

```bash
docker buildx build --load --tag minislurm:local \
  --file third_party/slurm/Dockerfile third_party/slurm

bazel run //third_party/slurm/cmd:cmd -- \
  -image=minislurm:local -workers=1 -force \
  -known-hosts-file="$HOME/.config/maestro/minislurm_known_hosts"
```

The launcher only uses an image already loaded into the local Docker daemon.
An omitted `-image` is an error for the source-image launcher. `-force` replaces
existing containers and the network with the selected name prefix (default
`minislurm`); do not use that prefix for unrelated containers. Keep the
launcher running in this terminal. It reports readiness once every requested
worker is idle. Increase `-workers` to `4` for the breakfix workflow example.

SSH is exposed at `127.0.0.1:2223` and the HTTP proxy at
`http://127.0.0.1:8081`. The CLI binds both to loopback. Run `bazel run
//third_party/slurm/cmd:cmd -- -h` for alternate ports and names.

## Readiness and secure SSH

After the launcher reports readiness, check the fixture:

```bash
curl --fail http://127.0.0.1:8081/info
docker exec minislurm-controller sinfo --noheader --Node --format='%N %T'
docker exec minislurm-controller srun -N1 hostname

ssh -p 2223 \
  -o StrictHostKeyChecking=yes \
  -o UserKnownHostsFile="$HOME/.config/maestro/minislurm_known_hosts" \
  root@127.0.0.1 sinfo
```

The disposable root password is `minislurm`. Do not expose this fixture to
remote users. Every container generates its own SSH host keys at startup.
The launcher reads the controller's public key through the trusted local
Docker connection and writes it to the dedicated `-known-hosts-file` path.
That file is replaced when the fixture restarts; do not point the flag at
your shared SSH `known_hosts`. This avoids trusting an unauthenticated
`ssh-keyscan` result or disabling host-key verification.

Maestro's [example configuration](../../config_files/examples/workflows.toml)
uses this dedicated file for SSH verification. Follow the
[breakfix example](../../examples/starlark/breakfix/README.md) for the rest
of its local dependencies and LLM configuration. The full example also
needs the BCM simulator; projecting that separate fixture is not part of
MiniSlurm's standalone build/start workflow.

## Smoke test and cleanup

To test the image independently of the launcher:

```bash
bash third_party/slurm/source_image_smoke_test.sh minislurm:local
```

The smoke test creates an isolated controller and worker, waits for readiness,
runs `srun -N1 hostname`, and removes its containers, network and volumes on
exit, including failure. It does not publish host ports.

Stop the launcher with `Ctrl-C`. It removes its containers, network and shared
volumes. The locally built image and dedicated known-hosts file remain for
reuse. Do not use a Docker-wide prune to clean up this fixture.

## GitHub CI

The projected repository's `MiniSlurm` workflow builds this same Dockerfile on
a native Linux amd64 Docker runner and executes the standalone smoke test.
It is separate from the Bazel/BuildBuddy jobs: Docker build and runtime work
stays on the runner, and no MiniSlurm image is published to a registry.

Default-branch pushes, manual runs, and the twice-weekly scheduled refresh
build and test the fixture. Other branch pushes and merge-queue runs compare
the cumulative changes to their base and build only when MiniSlurm or its
workflow changes. An unrelated change still receives a successful
`MiniSlurm smoke test` result; an unavailable comparison base runs the test
rather than silently skipping it.

BuildKit restores its `minislurm-linux-amd64` cache from GitHub Actions.
Only default-branch runs export the cache; other branches and the merge queue
are readers. The schedule keeps the cache active during quiet periods, but
eviction or a first run can still require a full build. This caches build
layers, not smoke-test results: each selected run starts fresh containers.

For a cold-build measurement, manually dispatch the workflow with `use-cache`
disabled. Repeat with it enabled to compare the image-build step duration and
cache-hit logs. The workflow retains smoke-test logs for 14 days. Repository
owners must add `MiniSlurm smoke test` to the required checks after confirming
successful branch and merge-queue runs; the workflow cannot set branch
protection itself.

## Build inputs and licenses

The development Dockerfile pins the multi-platform Ubuntu base by digest,
uses a dated, signed Ubuntu package snapshot, verifies the Slurm archive and
Pyxis commit archive by SHA-256, selects an explicit NVIDIA Container Toolkit
package version, and verifies the Enroot packages for each supported
architecture. Updating a source version requires updating its checksum too.
This is a networked development build, not a hermetic Bazel image build.
HTTPS bootstrap uses a dated, SHA-256-verified
[Mozilla CA bundle](https://curl.se/docs/caextract.html) (MPL-2.0), replaced
by Ubuntu's `ca-certificates` package during the build.

Upstream sources and licenses are available from
[Slurm](https://github.com/SchedMD/slurm/blob/slurm-24-11-6-1/COPYING) (GPL-2.0),
[Pyxis](https://github.com/NVIDIA/pyxis/blob/c908f63181e78d6b71a30d71f816009a8709c917/LICENSE) (Apache-2.0),
[Enroot](https://github.com/NVIDIA/enroot/blob/v3.5.0/LICENSE) (Apache-2.0), and
[NVIDIA Container Toolkit](https://github.com/NVIDIA/nvidia-container-toolkit/blob/v1.17.8/LICENSE) (Apache-2.0).
The image retains package copyright and license notices under `/usr/share/doc`.
No upstream source is vendored into this directory. This source-build workflow
does not publish an image; review the upstream licenses and source obligations
before redistributing a built image.
