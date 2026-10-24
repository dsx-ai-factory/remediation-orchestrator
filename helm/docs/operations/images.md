# Build and publish images

Use this page to build the NRO container image from application source, load it into
Docker or publish it to a registry, and understand the images the stack runs. The quick
starts include the standard commands. This page covers other source layouts, toolchains
and tag semantics.

## Build the NRO image

No published NRO image is supplied. If you already have a compatible image, skip the
build. For a shared cluster, use its repository and tag or digest in your state file
([Write your state file](../quick-start/shared-k8s.md#4-write-your-state-file)). For the
local quick start, make it available in Docker as `maestro:latest`, for example with
`docker pull` and `docker tag`.

`maestro` is NRO's historical runtime name. It remains in the application binary, Bazel
target names and the locally loaded image tag; these all refer to NRO.

A compatible image contains `/bin/maestro`, the UI assets and a `/bin/database-ready`
probe that accepts the retry flags bootstrap passes. A bare NRO binary, or an image
built before those flags existed, fails at the bootstrap `wait-postgres` init container.

Otherwise, build one from application source. The Helm module alone contains no
application image target. Run the commands below from the application source root, the
directory that contains `cmd/maestro/`. From a module that depends on the application
module, use the corresponding `@nv_maestro` labels instead:

| Source checkout | Local Docker load target | Registry push target |
| --- | --- | --- |
| [Remediation Orchestrator source](https://github.com/dsx-ai-factory/remediation-orchestrator) root, with `cmd/maestro/` | `//cmd/maestro:maestro.image.local_load` | `//cmd/maestro:maestro.image.push` |
| A module that depends on `nv_maestro` | `@nv_maestro//cmd/maestro:maestro.image.local_load` | `@nv_maestro//cmd/maestro:maestro.image.push` |

Use that source checkout's build prerequisites and Bazel version. The Helm module's
versions govern Helm tooling only. Docker must be running for the local load.

Before you leave the Helm module root, record it so you can return
([Where to keep your state file](../configuration/environments.md#where-to-keep-your-state-file)):

```sh
# Record the Helm module root while you are in it.
nro_helm_dir="$PWD"
```

Then, from the application source root:

```sh
# Build the image and load it into Docker as maestro:latest.
bazel run //cmd/maestro:maestro.image.local_load
# Print the loaded image's content-addressed ID.
docker image inspect --format '{{.Id}}' maestro:latest
```

Bazel builds the backend and frontend, assembles the image, and loads it into Docker as
`maestro:latest`. The image includes `/bin/maestro` and the standalone
`/bin/database-ready` probe used by bootstrap. Both binaries use the application’s
pinned pgx dependency. Rebuild this image when changing the probe; PostgreSQL readiness
needs no separate image.

The first build can take several minutes. Then return to the Helm module root, for
example with `cd "$nro_helm_dir"`. For a new local installation, continue with
[Create the cluster and install](../quick-start/local-k8s.md#create-the-cluster-and-install).
After a code change, follow [Rebuild and redeploy](maintenance.md#rebuild-and-redeploy).

## Build and publish your image

A shared cluster pulls the image from a registry. You need permission to push to the
chosen repository. The cluster must also be able to pull the image. For a private
registry, configure pull credentials in
[Create the namespace and Secrets](../quick-start/shared-k8s.md#3-create-the-namespace-and-secrets).

With the [image-build toolchain](#toolchain-and-architecture) available, sign in to your
registry and push a multi-architecture image from the application source root:

```sh
# Sign in to your registry.
docker login registry.example.invalid
# Build and push Linux amd64 and arm64 images.
bazel run //cmd/maestro:maestro.image.push -- \
  --repository registry.example.invalid/team/remediation-orchestrator \
  --tag 1.0.0
```

Always supply your registry repository. The target builds Linux amd64 and arm64 images
and pushes `--tag` together with the generated `0.0.0` and `commit` tags.

Those two tags are overwritten on each push. This source checkout defines no release
stamping configuration. Supply an explicit release tag with `--tag`, as above.

The runtime flags are those of the pinned
[rules_oci push implementation](https://github.com/bazel-contrib/rules_oci/blob/v2.2.7/oci/private/push.sh.tpl).

Return to the Helm module root, for example with `cd "$nro_helm_dir"`, and set the
repository and your explicit tag in your state file
([Write your state file](../quick-start/shared-k8s.md#4-write-your-state-file)). For a
digest, set `tag: ""` and `digest: sha256:<64 hex>`.

## Toolchain and architecture

The image build enables cgo and needs a C/C++ toolchain for the target Linux
architecture. The local target selects `linux/arm64` on an ARM64 host and `linux/amd64`
on an x86-64 host, including macOS hosts. The application source module
registers hermetic Zig cross-compilers for both Linux architectures; use the source
checkout's toolchain configuration rather than assuming its host compiler targets
Linux. The registry push target in [Build and publish your image](#build-and-publish-your-image)
builds both architectures and needs toolchains for both. Helm render tests do not
validate application image builds or their host-platform compatibility.

The `go_binary(name = "maestro", oci = True, ...)` macro in `cmd/maestro/BUILD.bazel`
generates the image targets, so they do not appear there by name. The binary-only
target, `//cmd/maestro:maestro`, does not package a deployable image.

## Bootstrap runtime

The Temporal Job runs a POSIX `sh` script, inlined by the chart, in the public
admin-tools image. No separate image build or load step is needed. Helmfile uses the
locked image, from the same Temporal release as the server, by default; set
`upstreamImages.temporalAdminTools` to select a mirror or compatible override. The
selected image must meet the bootstrap chart's
[image contract](../../charts/remediation-orchestrator-bootstrap/README.md#images).

PostgreSQL readiness uses `/bin/database-ready` in the NRO application image.
Rebuild that image to include the retry flags required by this chart.

## Next steps

- Install a locally loaded image:
  [Create the cluster and install](../quick-start/local-k8s.md#create-the-cluster-and-install).
- Deploy a pushed image to a shared cluster:
  [Write your state file](../quick-start/shared-k8s.md#4-write-your-state-file).
- Roll a new image onto a running deployment: [Upgrade](maintenance.md#upgrade).
- A build fails: [Preparation and rendering](troubleshooting.md#preparation-and-rendering).
