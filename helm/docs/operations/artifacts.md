# Build and consume artifacts

Use these pages to build the Remediation Orchestrator (NRO) Helm charts with Bazel and
then sign, publish, copy, and install them. You can build the charts as Helm packages, or
as an OCI bundle with or without the NRO image.

This page assumes that you know Bazel labels, Helm packages, OCI registries, and the
values your deployment needs. Builds write only local files. They load no image into a
container engine, push nothing, and sign nothing.

## Tasks

Read [Before you start](#before-you-start) first, then pick the page for your task:

| Page | Use it to |
| --- | --- |
| [Build artifacts](artifacts-build.md) | Build the charts and bundles. Find the outputs and set shared shell variables. Use a package with Helm |
| [Publish artifacts to a registry](artifacts-publish.md) | Publish the image and charts with Bazel, or copy them with ORAS. The Bazel target builds the bundle first |
| [Sign and verify provenance](artifacts-sign.md) | Sign the bundle's provenance statement with a key file, a KMS key, or an OIDC identity, and verify the signature |
| [Move a bundle to another machine](artifacts-move.md) | Archive a bundle and use it where there is no Bazel or checkout |
| [Troubleshoot artifacts](artifacts-troubleshooting.md) | Match a symptom to its cause and fix |

## What you can build

Both bundles hold the two NRO charts:

- `//:charts_bundle` has no image. Build it from the Helm module root.
- `//:charts_with_image_bundle` adds the NRO image and presets `image.digest`. Build it
  from the application source root.

Each bundle `<target>` has a signing target, `<target>_attest`, and a publish target,
`<target>_publish`. [Artifact targets](../../BAZEL.md#artifact-targets) lists every target
and output. The image bundle does not cover a disconnected installation. It holds no other
image, upstream chart, or other input that such an installation needs.

## Before you start

Bazel commands on these pages run from one of two directories:

- **Helm module root:** the directory with the `nro_helm` `MODULE.bazel`, which is `helm/`
  in an application source checkout.
- **Application source root:** the directory that contains `cmd/maestro/` and `helm/`.

What you need depends on the task. Find yours in this list:

- **Chart packages and the chart-only bundle:** the Helm module root and Bazel at the
  version in its `.bazelversion` ([Bazel integration](../../BAZEL.md)). They need no
  application source, Go toolchain, container engine, cluster, or registry credentials.
  Bazel's Python launchers start through a `python3` on `PATH`.
- **The image bundle:** the application source root of a public application source
  checkout, with its image-build toolchains for both Linux architectures
  ([Toolchain and architecture](../../../docs/docs/deployment/images.md#toolchain-and-architecture)). It needs no
  container engine.
- **Copy to a registry:** permission to push to the repositories you choose and, for a
  deployment, a cluster that can pull from them.
- **Sign or verify provenance:** a key file, a KMS key, or an OIDC identity of your own,
  and the signing infrastructure your organization approves. The module supplies none,
  and these targets add no CI job.

The first build downloads modules and tools.
[Network use](../reference/bazel-network.md#network-use) lists what Bazel fetches.

The commands on these pages run ORAS, Helm, jq, and Cosign through their pinned labels
([Pinned tools](../../BAZEL.md#pinned-tools)). Installed tools also work, at the versions
in [`bazel/tools.lock.json`](../../bazel/tools.lock.json).

`bazel run` starts each tool in another directory, so pass absolute paths. In a bash or
zsh shell, define these functions in the root that you run Bazel from:

```sh
# The pinned tool labels: //tools in the Helm module root. In the application source
# root or another module, set tools=@nro_helm//tools instead.
tools=//tools
run_oras() { bazel run "${tools}:oras" -- "$@"; }
run_helm() { bazel run "${tools}:helm" -- "$@"; }
run_jq() { bazel run "${tools}:jq" -- "$@"; }
run_cosign() { bazel run "${tools}:cosign" -- "$@"; }
```

Bazel prints its progress to standard error, so command substitution captures only the
tool's output. Without Bazel, define the same functions with installed tools on `PATH`:

```sh
# Installed tools on PATH replace the pinned Bazel labels.
run_oras() { oras "$@"; }
run_helm() { helm "$@"; }
run_jq() { jq "$@"; }
run_cosign() { cosign "$@"; }
```

Write summaries, Sigstore bundles, signing configurations and archives outside the
checkout. `--config=stamp` takes the release version only from a checkout with no
untracked files, so a file written into it makes the next stamped build fall back to the
digest version. Set `out_dir` in the same shell:

```sh
# A directory outside the checkout for the files these pages write.
out_dir="$HOME/nro-artifacts"
mkdir -p "$out_dir"
```

## Know which digest you have

A digest is the SHA-256 hash of a file's contents. The bundle's root index lists its
charts and optional image as children. Use the digest that matches your task:

| Digest or file | Where it comes from | Use it with |
| --- | --- | --- |
| Bundle digest (`$root`) | The `<target>.digest` file of a bundle | ORAS, to copy the whole bundle; Cosign, as the subject of the bundle's provenance |
| Chart manifest digest (`$chart_digest`) | A `chart` child of the root index, or the `.digest` file of a `//charts:*_oci` target | ORAS, to copy one chart; Helm, after you copy the chart to its own repository |
| Image digest (`$image_digest`) | The `image` child of the root index | ORAS, to copy the image; the charts' `image.digest` value, which the image bundle's charts already hold |
| Package file | The `.tgz` from a `//charts:*_package` target, or a chart extracted from a bundle | Helm, directly |

Neither Helm nor a container engine reads the root index, so copy a chart or the image
out of the bundle first. The image digest is the digest of the original
multi-architecture image index, which the bundle keeps unchanged. Never use the bundle
digest or a chart digest as `image.digest`.

## Related guides

- Build, load, or push the image alone: [Build and publish images](../../../docs/docs/deployment/images.md).
- Every rule attribute, provider, and output: [Bazel artifact rules](../reference/bazel-rules.md).
- Every provenance field and the signing rule:
  [Provenance statement](../reference/bundle-format.md#provenance-statement) and
  [nro_oci_attest](../reference/bazel-rules.md#nro_oci_attest).
- Bundle layout:
  [Bundle and provenance formats](../reference/bundle-format.md).
- The tests that cover these artifacts: [Validation](../../VALIDATION.md).
- Configure and install the charts: the
  [application chart](../../charts/remediation-orchestrator/README.md) and the
  [bootstrap chart](../../charts/remediation-orchestrator-bootstrap/README.md).
