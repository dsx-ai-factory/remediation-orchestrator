# NVIDIA Remediation Orchestrator Helm deployment

NVIDIA Remediation Orchestrator (NRO) runs datacenter workflows, such as diagnostics and
break/fix remediation. Workflows are scripts written in Starlark, a small dialect of
Python. Temporal provides durable execution, so workflows can wait for external systems
or people and recover after a service restart.
NRO also serves a web UI and API for its workflows.

Use the `helm/` directory to deploy NRO on Kubernetes. Helm installs packaged Kubernetes
resources called charts; each installed chart is a release. Helmfile coordinates the
stack's releases and their installation order, and is the standard operator interface
here.

Helmfile combines two charts from this checkout with pinned upstream charts to install
PostgreSQL, Temporal, telemetry and NRO. Bootstrap Jobs prepare the NRO database schema
and Temporal before Helmfile installs or upgrades NRO. You can also install the charts
individually with plain Helm. The independent Bazel module `nro_helm` runs the tests and
builds chart packages and OCI bundles with pinned tools.

## Install the stack

Choose where to run NRO. Each quick start covers the whole installation: preparing the
image, installing the stack and checking the result. The local guide ends at a working
web UI, and the shared guide also verifies sign-in:

| Where | Guide |
| --- | --- |
| A disposable cluster on your machine, with no login | [Quick start: Local K8s](docs/quick-start/local-k8s.md): commands for kind, plus instructions for k3d, minikube or another local cluster with an explicit context |
| An existing cluster other people use, with authentication and a public URL | [Quick start: Shared K8s](docs/quick-start/shared-k8s.md): uses an existing Dex, ingress controller and registry |

## Get the checkout

One checkout of the public repository holds both the application source and this Helm
module:

```sh
# Clone the public repository.
git clone https://github.com/dsx-ai-factory/remediation-orchestrator.git
# Enter the Helm module root, where the deployment commands run.
cd remediation-orchestrator/helm
```

The clone root is the application source root, the directory containing `cmd/maestro/`.
Image builds run there. Run deployment commands from its `helm/` directory, the Helm
module root, using `helmfile -f ./helmfile <args>`. The guides name the directory each
command runs in.

A copy of the Helm module obtained on its own, such as a
[Bazel module](BAZEL.md#add-the-module) dependency, contains no application source, so
you cannot build the NRO image from it. Use a compatible image you already have, or build
one from a separate application source checkout
([Build and publish images](../docs/docs/deployment/images.md)).

## Example environments

Every Helmfile command selects an environment with `-e`. The module supplies two
examples. `local` installs an unauthenticated stack pinned to the local kind cluster.
`dev` installs an authenticated stack on your current cluster, configured by your own
state file.

Neither name is required for your own installations. Reuse `dev` with another state
file, or declare an environment of your own
([Environments and state](docs/configuration/environments.md)).

## Already installed?

| Task | Guide |
| --- | --- |
| Change authentication, backing services or chart values | [Authentication and access](docs/configuration/access.md), [Databases, Temporal, and telemetry](docs/configuration/services.md), [Environments and state](docs/configuration/environments.md) |
| Rebuild, upgrade, deploy scripts or remove a deployment | [Update and remove deployments](docs/operations/maintenance.md) |
| Build chart packages or an OCI bundle of the charts and NRO image, copy it to a registry or another machine, or sign and verify its provenance | [Build and consume artifacts](docs/operations/artifacts.md) |
| Diagnose a failure or a validation message | [Troubleshooting](docs/operations/troubleshooting.md) |

## Reference

- [Tools and compatibility](docs/reference/tools.md): prerequisites, tool
  installation and the support matrix.
- [Stack reference](docs/reference/stack.md): releases, wiring, glossary and
  layout.
- [Design](DESIGN.md): the release graph and design decisions, with known limits.
- [Application chart](charts/remediation-orchestrator/README.md) and
  [bootstrap chart](charts/remediation-orchestrator-bootstrap/README.md): plain-Helm
  usage of each chart.
- [Bazel integration](BAZEL.md): how to add `nro_helm` to another Bazel module and use its
  targets and pinned tools.
- [Bazel artifact rules](docs/reference/bazel-rules.md): the rules for building your own
  artifacts.
- [Validation](VALIDATION.md): the cluster-free test suites.

An AI coding agent working in this checkout can load the
[NRO Helm skill](skills/nro-helm/SKILL.md); its links resolve inside the checkout.
