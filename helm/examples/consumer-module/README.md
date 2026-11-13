# Example module that consumes nro_helm

This directory, `nro_helm_consumer_example`, is a Bazel module of its own. It builds NRO
chart artifacts with the public rules of `nro_helm`, without Helmfile, a cluster, or a
container image. To run it as it is, follow [Build it](#build-it). To start your own
module, copy this directory and first make the three changes in
[Root configuration](#root-configuration).

[Bazel integration](../../BAZEL.md) covers adding the module and its targets.
[Bazel artifact rules](../../docs/reference/bazel-rules.md) documents every rule this
example uses.

## What it builds

[`BUILD.bazel`](BUILD.bazel) defines five targets:

| Target | Rule | Result |
| --- | --- | --- |
| `//:remediation_orchestrator_package` | `nro_helm_package` | The application chart as `remediation_orchestrator_package.tgz` |
| `//:remediation_orchestrator_oci` | `nro_helm_oci` | That package as a native Helm chart OCI layout, with its manifest digest |
| `//:charts_bundle` | `nro_oci_bundle` | A chart-only bundle of that chart and the `nro_helm` bootstrap chart |
| `//:charts_bundle_attest` | `nro_oci_attest` | The signing target for `//:charts_bundle` |
| `//:charts_bundle_publish` | `nro_oci_publish` | The publish target for `//:charts_bundle` |

The package's `chart_root = "charts/remediation-orchestrator"` is relative to `@nro_helm`,
the repository that owns the sources, not to this module. The bundle's bootstrap child
comes from `nro_helm` itself: `@nro_helm//charts:remediation_orchestrator_bootstrap_oci`.

## Build it

You need the Bazel version in [`.bazelversion`](.bazelversion). You can run it through
Bazelisk, for example. Run these commands from this directory:

```sh
# Build every target, with the packaged Chart.yaml as JSON. The bundle's
# provenance statement is a default output.
bazel build //... --output_groups=+metadata
# Print the output paths of the bundle layout, its digest file, and its statement,
# relative to the directory that `bazel info execution_root` prints.
bazel cquery --output=files //:charts_bundle
```

The first build downloads `nro_helm`'s dependencies and pinned tools
([Network use](../../docs/reference/bazel-network.md#network-use)). The build actions
request no network, and sandboxed execution enforces that request. They write local files
only.

### Use the outputs

Stay in this directory to use the outputs. They are directly under the path that
`bazel info bazel-bin` prints, without the Helm module's `charts/` prefix. This example's
`.bazelrc` disables the `bazel-bin` convenience symlink, so use the absolute path in
`$bin` below. Run the pinned tools as `@nro_helm//tools:<tool>`:

```sh
# This module's output directory; build and query with the same flags.
bin="$(bazel info bazel-bin)"
# Show the packaged chart metadata.
bazel run @nro_helm//tools:helm -- show chart "$bin/remediation_orchestrator_package.tgz"
# Render the package with your deployment's values; bazel run needs an absolute path.
bazel run @nro_helm//tools:helm -- template remediation-orchestrator \
  "$bin/remediation_orchestrator_package.tgz" -f /absolute/path/to/your-values.yaml
```

This module has no values file of its own. Pass the values your deployment needs, as the
[application chart](../../charts/remediation-orchestrator/README.md#important-values)
describes.

### Continue with the artifact guide

To list the bundle's children, copy a chart with ORAS, or sign and verify its
provenance, follow [Build and consume artifacts](../../docs/operations/artifacts.md) in
the same shell:

1. Define the tool functions from
   [Before you start](../../docs/operations/artifacts.md#before-you-start) with
   `tools=@nro_helm//tools`.
2. Set `bundle="$bin/charts_bundle"`.
3. Run [Set the bundle variables](../../docs/operations/artifacts-build.md#set-the-bundle-variables).
4. To sign, follow
   [Sign the bundle provenance](../../docs/operations/artifacts-sign.md#sign-the-bundle-provenance)
   from this directory with `//:charts_bundle_attest`. Cosign needs `--bundle <path>`, the
   Sigstore bundle that it writes.
5. To publish, run `bazel run //:charts_bundle_publish -- --registry <registry>/<prefix>`
   from this directory
   ([Publish with Bazel](../../docs/operations/artifacts-publish.md#publish-with-bazel)).

## Root configuration

Bazel applies only this module's own configuration, never `nro_helm`'s. When you copy
this directory, make the changes in the last column. Those settings exist only because this
example sits inside the Helm module:

| File | Setting | In your own repository |
| --- | --- | --- |
| [`MODULE.bazel`](MODULE.bazel) | `bazel_dep(name = "nro_helm", version = "0.1.0")` and a `local_path_override` to the Helm module around this directory | Replace `local_path_override` with a pinned `git_override` or `archive_override` ([Add the module](../../BAZEL.md#add-the-module)) |
| [`.bazelrc`](.bazelrc) | No network for sandboxed actions by default; no build event, remote cache, or remote execution uploads; `--lockfile_mode=off`; no convenience symlinks; an optional `user.bazelrc` | Drop `--lockfile_mode=off` and `--experimental_convenience_symlinks=ignore` |
| [`.bazelversion`](.bazelversion) | The Bazel version, the same as the Helm module's | Keep |
| [`.gitignore`](.gitignore) | Convenience symlinks, `user.bazelrc`, and `/MODULE.bazel.lock` | Remove the `/MODULE.bazel.lock` line, then commit your generated `MODULE.bazel.lock`; Git does not add an ignored lockfile |

Put registry and download mirrors in `user.bazelrc`
([Networks that need a mirror](../../docs/reference/bazel-network.md#networks-that-need-a-mirror)).

## Add an image

This example bundles no image. To bundle an image unchanged, set `image` on
[nro_oci_bundle](../../docs/reference/bazel-rules.md#nro_oci_bundle). To also pin both NRO
charts' values to it, use
[nro_charts_with_image_bundle](../../docs/reference/bazel-rules.md#nro_charts_with_image_bundle).
An image that your module builds uses your module's toolchains and configuration.
