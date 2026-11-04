# Tools and compatibility

This page lists the tools the stack needs and explains how to install them with the same
checksum policy as the tests. It also lists the versions the charts, tests and hosts
support.

## Prerequisites

Install Python **3.12 or later**, Helm **3.19.4 or later (including Helm 4)** and
Helmfile **1.8.1**. Repository checks run both chart suites with the pinned Helm 3.19.4
and 4.3.0. Helmfile render tests use Helm 4.3.0 with Helmfile 1.8.1. Those test pins do
not raise the minimum Helm version. Source image builds and repository tests need Bazel.
For image builds, use the application checkout's
[build prerequisites](../../../README.md#prerequisites)
and Bazel version. Repository tests also use jq and yq. Native Helmfile operations do
not need Bazel, jq or yq ([Support matrix](#support-matrix)).
`sync` needs no Helm plugin; `diff` and `apply` need one
([Optional diff and apply](../operations/maintenance.md#optional-diff-and-apply)).

| Tool | Purpose | Installation |
| --- | --- | --- |
| Python 3.12 or later | Validate Helmfile state on every command and run checks before releases are installed or upgraded | Install through your operating system or Python distribution; check `python3 --version`. No pip packages are needed on the host |
| Helm, Helmfile | Helm installs charts; Helmfile coordinates the stack's releases and their order | [Install native tools](#install-native-tools) |
| kubectl | Inspect and manage cluster resources, and run the stack's readiness checks | [Install native tools](#install-native-tools) |
| Docker and kind | The supplied local kind example only: Docker holds the image and runs the nodes; start its daemon before building. Other local clusters bring their own tools ([Use another local cluster](../quick-start/local-k8s.md#use-another-local-cluster)) | [Docker installation](https://docs.docker.com/get-docker/), [kind quick start](https://kind.sigs.k8s.io/docs/user/quick-start/) |
| A configured Linux C/C++ toolchain | Source image builds enable cgo | Follow the application checkout's build prerequisites; the application source module registers hermetic Linux cross-compilers ([Toolchain and architecture](../../../docs/docs/deployment/images.md#toolchain-and-architecture)) |
| curl | Health requests | Your operating system's package manager |

## Install native tools

Use the upstream [Helm binary installation](https://helm.sh/docs/intro/install/)
and [Helmfile releases](https://github.com/helmfile/helmfile/releases/tag/v1.8.1).
For the same version and checksum policy as the tests, select each tool's entry in
[`bazel/tools.lock.json`](../../bazel/tools.lock.json) for your OS (`linux` or `macos`)
and CPU (`x86_64` or `arm64`). Choose `helm3` for Helm 3.19.4 or `helm` for Helm 4.3.0,
and `helmfile` for Helmfile 1.8.1; both Helm entries contain an executable named `helm`:

1. Download its `url` and compare `shasum -a 256 <archive>` with that entry's `sha256`.
2. Unpack the archive and copy the binary at its `file` path into a directory on `PATH`.
3. Check `helm version --short` and `helmfile --version` before deploying.

Install [kubectl](https://kubernetes.io/docs/tasks/tools/) within one minor version of
your API server, and check `kubectl version`. The chart's Kubernetes floor is not a
client compatibility promise. The readiness hooks use the `kubectl` on `PATH`.

To use another Helm executable, set `HELMFILE_HELM_BINARY=/absolute/path/to/helm`. This
selects the binary for both Helmfile and the schema checks; `--helm-binary` alone does
not configure the schema checks. Native operations retain your Helm configuration,
cache, plugins and registry credentials. Initial chart preparation and container image
pulls need network access, so do not use `--skip-deps` or `--skip-refresh` with an empty
cache.

## Support matrix

The first table lists what native Helmfile operations need. Chart API floors, render
test versions and live client compatibility are separate contracts. The chart READMEs
state their own floors, and the [validation limits](../../VALIDATION.md#limits) record
the Kubernetes versions the tests render at. Those renders do not establish a
live-cluster compatibility matrix.

| Component | Requirement | Basis |
| --- | --- | --- |
| Kubernetes, the Helmfile stack with the managed CNPG operator (`cnpg.install: true`, the `local` default) | 1.29 or later | The pinned `cnpg/cloudnative-pg` 0.29.1 chart requires `>=1.29.0-0` |
| Kubernetes, the Helmfile stack with managed Temporal (`temporal.mode: managed`) | No floor of its own | The pinned `temporal/temporal` 1.7.0 chart declares no `kubeVersion`; the CNPG row above applies when the stack installs the operator. External Temporal adds no floor either |
| Kubernetes, the NRO and bootstrap charts alone | 1.21 or later | `kubeVersion: ">=1.21.0-0"` in each `Chart.yaml`; the newest built-in API they render is the `policy/v1` PodDisruptionBudget |
| Helm | 3.19.4 or later, including Helm 4 | CI runs both local chart suites with the pinned Helm 3.19.4 and 4.3.0; Helmfile render tests use 4.3.0 with Helmfile 1.8.1. The upstream `temporal/temporal` chart's Helm 3 compatibility is its own CI contract. These CI pins do not raise the minimum Helm version. TOML and Helm 4.0.0 rendering caveats are in the [NRO chart requirements](../../charts/remediation-orchestrator/README.md#requirements) |
| Helmfile | 1.8.1, tested | Pinned in `bazel/tools.lock.json`; no older version is tested |
| Python | 3.12 or later on the host | Host tasks use the standard library; the Temporal bootstrap Job runs a shell script in the admin-tools image and needs no Python |
| kubectl | Within one minor of the API server | Readiness hooks use `kubectl` on `PATH`; follow the [official skew policy](https://kubernetes.io/releases/version-skew-policy/#kubectl). This choice does not change chart API floors |
| Host OS | macOS arm64 and Linux amd64 | Linux amd64 is the CI host |

The next table lists tools that repository tests or source image builds use. Native
Helmfile operations do not need them:

| Tool | Version | Basis |
| --- | --- | --- |
| jq, yq (mikefarah) | 1.7.1, 4.54.1, pinned | Pinned in `bazel/tools.lock.json` for the tests; no other version is tested |
| Bazel | 9.0.0, tested; all versions >=9.0.0 allowed by the module | `.bazelversion` pins 9.0.0. `bazel_compatibility = [">=9.0.0"]` sets no upper bound; other versions are untested |
| Python under Bazel | 3.12, pinned, for build actions and tests | The module requests a Python 3.12 toolchain. The signing and publish launchers run on the root module's default Python toolchain, without a configuration transition. The module's tests run them on Python 3.12 |

## Next steps

- Install the stack: [Local K8s](../quick-start/local-k8s.md) or
  [Shared K8s](../quick-start/shared-k8s.md).
- Use the pinned tools from another Bazel module: [Bazel integration](../../BAZEL.md).
