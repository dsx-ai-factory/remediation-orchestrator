# Use the NRO Helm stack from Bazel

The `helm/` directory is the Bazel module `nro_helm`. This guide shows how to add it
to your own Bazel module and run the stack's tests from there. Operator commands use
[native Helmfile](docs/reference/tools.md#prerequisites) without Bazel. The test interfaces in
this guide require Bazel; use the version in `.bazelversion`, for example through
[Bazelisk](https://github.com/bazelbuild/bazelisk). The
[support matrix](docs/reference/tools.md#support-matrix) says which Bazel versions are tested and
which are allowed.

| You want to | Use |
| --- | --- |
| Depend on `nro_helm` from your module | [Add the module](#add-the-module) |
| Use the pinned tools | [Pinned tools](#pinned-tools) |
| Run the stack's tests | [VALIDATION.md](VALIDATION.md) |

When run from `helm/`, the labels start with `//`. From a module that depends on
`nro_helm`, write `@nro_helm//` instead, for example `bazel test @nro_helm//:tests`.

## Add the module

`nro_helm` is in no registry yet, so pin it with a `bazel_dep` and one
[override](https://bazel.build/external/module#overrides) in your `MODULE.bazel`
([Bzlmod](https://bazel.build/external/overview) is Bazel's module system). The module
lives in the `helm/` directory of the public repository. For CI, pin a pushed commit:

```starlark
bazel_dep(name = "nro_helm", version = "0.1.0")

git_override(
    module_name = "nro_helm",
    remote = "https://github.com/dsx-ai-factory/remediation-orchestrator.git",
    strip_prefix = "helm",
    commit = "<full commit SHA>",
)
```

| Override | When | Shape |
| --- | --- | --- |
| `git_override` | CI and shared branches | `remote`, a full `commit`, and `strip_prefix = "helm"`, as above |
| `local_path_override` | Working on both repositories at once; CI cannot fetch a local path | `local_path_override(module_name = "nro_helm", path = "../remediation-orchestrator/helm")` |
| `archive_override` | A mirror that serves a byte-stable archive | `urls`, `integrity = "sha256-<base64>"` and `strip_prefix` (include `/helm` for a whole-repository archive) |

Then check the setup:

```sh
# Run the module's tests from your module.
bazel test @nro_helm//:tests
```

What changes in your module:

| Item | Effect |
| --- | --- |
| Dependencies | Direct dependencies are rules_multitool 1.11.1 and rules_python 2.0.1 from the Bazel Central Registry. Bazel raises lower consumer versions to these minimums; `--check_direct_dependencies` warns until you bump your own `bazel_dep` |
| Tool pins | The tools live in `nro_helm_tools`, a rules_multitool hub of their own. This generated repository holds only this module's tool downloads, so your `@multitool` hub and its pins are unaffected. If your module also uses the `multitool` extension from `@rules_multitool//multitool:extension.bzl`, rules_multitool 1.11.1 reports `nro_helm_tools` as your direct dependency. Unless you already import it, Bazel then warns that it is not imported, and `bazel mod tidy` adds it to that extension's `use_repo`. Both the warning and the import are harmless. Modules that do not use the extension get no warning and need no import. Reference the tools as `@nro_helm//tools:<tool>`, never through that hub |
| Python | The module requests a Python 3.12 toolchain; your default Python is unchanged |
| Settings | Only your own `.bazelrc`, registries and downloader configuration apply; `nro_helm`'s do not |

## Pinned tools

`bazel/tools.lock.json` pins each tool for Linux and macOS on x86_64 and arm64:

| Tool | Label |
| --- | --- |
| Helm | `//tools:helm` |
| Helmfile | `//tools:helmfile` |
| yq (mikefarah) | `//tools:yq` |
| jq | `//tools:jq` |
| kubectl | `//tools:kubectl` |
| oras | `//tools:oras` |

The [support matrix](docs/reference/tools.md#support-matrix) lists the Helm,
Helmfile, jq and yq versions, and the lock records the version of every pinned tool. The labels
work with `bazel run`, in `data` and with
[`$(rlocationpath ...)`](https://bazel.build/reference/be/make-variables#predefined_label_variables),
which gives a runfiles path a test can resolve at run time. The list of tools is
`TOOLS` in `bazel/private/common.bzl`, which `//tools` reads. The lock also pins Helm
3.19.4 as `helm3`, used only by the `*_helm3_test` chart suites and not exposed under
`//tools`. These test pins do not set the native deployment minimum; native Helmfile
supports Helm 3.19.4 or later, including Helm 4
([prerequisites](docs/reference/tools.md#prerequisites)). The bootstrap chart's
[image contract](charts/remediation-orchestrator-bootstrap/README.md#images) covers the
runtime its mounted Python tasks need. To bump a tool, follow the
[upgrade steps](VALIDATION.md#upgrading-a-pinned-tool).

## Network use

| Activity | Network |
| --- | --- |
| Fetching modules, tools and upstream chart archives | Downloads when required inputs are not cached. Bazel verifies each against its recorded checksum, sha256 for this module's tool and chart locks |
| Every `nro_helm` test | Designed to use downloaded inputs without network. The `block-network` execution tag requests blocking under sandboxed execution; the module's `.bazelrc` also sets `--sandbox_default_allow_network=false`. These settings do not establish a network boundary for unsandboxed or externally configured execution |
| Helmfile's update check | Disabled: the tests set `HELMFILE_UPGRADE_NOTICE_DISABLED` |

The supplied Helm-module and CI configuration names no remote cache. It disables
build-event uploads (`--bes_backend`) and remote cache writes. It also disables remote
execution. These settings are in the Helm module's `.bazelrc` and CI flags. Flags from
your own `~/.bazelrc`, a `user.bazelrc` or the root module of a consuming repository
still apply, so check those if they might name a remote service.

The [CI job](VALIDATION.md#ci) retains failed test logs. A consumer owns its CI runner,
mirrors, credentials and publication jobs; the provider needs none of those private
settings to build or test.

## Networks that need a mirror

By default Bazel fetches modules from the Bazel Central Registry and tools from their
publishers. On a network that reaches the internet only through a mirror, point Bazel at
the mirror in a `user.bazelrc` at the Helm module root. The root `.bazelrc` imports that
file when it exists, and Git ignores it.

| Host | What `nro_helm` fetches from it |
| --- | --- |
| `bcr.bazel.build`, `mirror.bazel.build` | Module metadata and sources |
| `github.com` | Helmfile, jq, yq and oras; the upstream chart archives; the Python interpreter; module source archives |
| `get.helm.sh` | Helm |
| `dl.k8s.io`, `cdn.dl.k8s.io` | kubectl |

```text
# user.bazelrc
common --registry=https://bcr-mirror.example.org/
common --downloader_config=/path/to/downloader_config.txt
common --lockfile_mode=off
```

```text
# downloader_config.txt
rewrite (github.com)/(.*) https://mirror.example.org/github/$2
rewrite (get.helm.sh)/(.*) https://mirror.example.org/helm/$2
allow bcr-mirror.example.org
allow mirror.example.org
allow dl.k8s.io
allow cdn.dl.k8s.io
block *
```

Bazel checks `allow` and `block` against the rewritten URL and against registry fetches
too, so each mirror host needs its own `allow` line before `block *`.
`--lockfile_mode=off` keeps mirror URLs out of the committed `MODULE.bazel.lock`. Bazel
then neither checks nor updates the lockfile, including its registry metadata.
Tool and chart archives are still checked against the sha256 values in this module's
locks. Registry metadata is not checked, and it also supplies the module source hashes,
so use a registry mirror you trust.
Credentials for the mirror belong in `~/.netrc` or a credential helper, never in these
files. A module that depends on `nro_helm` sets the same flags in its own configuration.

These mirror settings cover Bazel downloads. Native Helmfile needs access to its chart
repositories unless you provide its own persistent cache.
