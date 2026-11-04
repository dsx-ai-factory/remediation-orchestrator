# Build artifacts

Build the chart packages and bundles, find the outputs, and use a package with Helm.
First define the tool functions in [Before you start](artifacts.md#before-you-start).

## Build the chart artifacts

From the Helm module root, build both chart packages and the chart-only bundle. This also
writes each packaged `Chart.yaml` as JSON and the bundle's unsigned provenance statement:

```sh
bazel build //charts:remediation_orchestrator_package \
  //charts:remediation_orchestrator_bootstrap_package //:charts_bundle --output_groups=+metadata
```

Bazel packages each chart with the pinned Helm. The packages keep the `version` from each
source `Chart.yaml` and have no `appVersion`. A package holds only the chart's
`Chart.yaml`, `values.yaml`, `values.schema.json`, `LICENSE`, `README.md`, `.helmignore`,
`templates/`, and `examples/` (application chart) or `files/` (bootstrap chart), never a
`*.local.yaml` file. Each chart's `.helmignore` then applies.

## Optional: build the bundle with the NRO image

From the application source root, build the image bundle:

```sh
# Build both platform images and the image-pinned charts, then write the bundle and
# its unsigned provenance statement; nothing is loaded or pushed.
bazel build //:charts_with_image_bundle
```

The build creates the NRO image for Linux amd64 and arm64 from this checkout, as the push
target in [Build and publish your image](../../../docs/docs/deployment/images.md#build-and-publish-your-image) does. The
bundle holds the complete image index. The first build can take several minutes.

The bundle's charts preset `image.digest` to the bundled image's index digest and set
`image.tag` to an empty string. When you deploy, you set only `image.repository`
([Copy the image for the cluster](artifacts-publish.md#copy-the-image-for-the-cluster)).
The bundle does not attest that a chart and the image are compatible.

The charts get a [digest version](../reference/bazel-rules.md#nro_helm_package),
`<x.y.z>-<64 hex>`, unique to the image digest. Their `appVersion` uses that version with
`+` changed to `_`. This is also the default image tag used by the publish target. The
default bundle tag is `<x.y.z>-bundled-<64 hex>`.

An official release takes the NRO release version instead. Build from a clean checkout,
with no untracked files, whose HEAD carries the release tag `vX.Y.Z` or `vX.Y.Z-rc.N`, with
stamping:

```sh
# On a clean checkout of tag v0.1.0: charts 0.1.0, image tag 0.1.0, bundle tag 0.1.0-bundled.
bazel build //:charts_with_image_bundle --config=stamp
```

Without such a tag, `--config=stamp` keeps the digest version. Stamping writes the build
time into the NRO binary, which changes the image digest. Sign a stamped build in the run
that publishes it
([Sign and publish in one run](artifacts-publish.md#sign-and-publish-in-one-run)).

Publish a release version once, and never overwrite it. A new release stamp changes the
image digest. The next publish is refused unless you pass `--force`. That flag would
replace the charts under the same version. Prefer a registry repository with immutable
tags. Keep the charts of `//:charts_bundle` out of it, because they carry the source
`x.y.z` without a digest.

## Locate the outputs

`bazel info bazel-bin` prints the output directory of the module you build in. Pass it
the same flags you build with. From the Helm module root, find the outputs:

```sh
# Find the output directory.
bin="$(bazel info bazel-bin)"
# The packages and the packaged Chart.yaml of the application chart.
ls "$bin/charts/remediation_orchestrator_package.tgz" \
  "$bin/charts/remediation_orchestrator_package.chart.json"
# The chart-only bundle and its digest.
bundle="$bin/charts_bundle"
cat "$bundle.digest"
# The bundle's unsigned provenance statement.
run_jq . "$bundle.provenance.json"
```

From another root, find the bundle this way:

- **The image bundle:** from the application source root, set
  `bin="$(bazel info bazel-bin)"`, adding your build flags to that command. Then set
  `bundle="$bin/charts_with_image_bundle"`.
- **`@nro_helm//:charts_bundle` built from another module:** run `bazel cquery
  --output=files @nro_helm//:charts_bundle` with your build flags. It prints each output
  relative to the directory that `bazel info execution_root` prints. Set `bundle` to the
  layout directory, the path without a `.digest` or `.provenance.json` suffix.

### Set the bundle variables

After you set `bundle`, this block sets the variables that later sections use. It selects
each child by role and chart name, not by position. Run it again after every build of the
bundle, including the build inside a `bazel run` of its signing or publish target:

```sh
# The bundle digest and the root index blob in the layout.
root="$(cat "$bundle.digest")"
index="$bundle/blobs/sha256/${root#sha256:}"
# The application chart's manifest digest.
chart_digest="$(run_jq -r '.manifests[]
  | select(.annotations["com.nvidia.nro.bundle.role"] == "chart"
    and .annotations["org.opencontainers.image.title"] == "remediation-orchestrator")
  | .digest' "$index")"
# The application chart's version, for its version tag.
chart_version="$(run_jq -r '.manifests[]
  | select(.annotations["com.nvidia.nro.bundle.role"] == "chart"
    and .annotations["org.opencontainers.image.title"] == "remediation-orchestrator")
  | .annotations["org.opencontainers.image.version"]' "$index")"
# The NRO image index digest; empty for a bundle without an image.
image_digest="$(run_jq -r '.manifests[]
  | select(.annotations["com.nvidia.nro.bundle.role"] == "image") | .digest' "$index")"
# The Sigstore bundle that holds this bundle's signed provenance, in this directory.
sigstore="$PWD/$(basename "$bundle").sigstore.json"
```

To list every child, print its role, chart name, chart version, and digest. Each line
starts with `chart` or `image`:

```sh
# Print role, chart name, chart version, and digest of every child.
run_jq -r '.manifests[] | [.annotations["com.nvidia.nro.bundle.role"],
  (.annotations["org.opencontainers.image.title"] // "-"),
  (.annotations["org.opencontainers.image.version"] // "-"), .digest] | @tsv' "$index"
```

## Use a chart package with Helm

The `.tgz` files are plain Helm packages. Pass them to `helm show`, `helm template`,
`helm install`, or `helm upgrade` in place of a chart directory. From the Helm module
root, render the application chart with its local example values:

```sh
# Show the packaged chart metadata.
run_helm show chart "$bin/charts/remediation_orchestrator_package.tgz"
# Render the package with example values; nothing reaches a cluster.
run_helm template remediation-orchestrator \
  "$bin/charts/remediation_orchestrator_package.tgz" \
  -f "$PWD/charts/remediation-orchestrator/examples/local.yaml"
```

The chart READMEs describe each chart's required values and plain-Helm installation
([application chart](../../charts/remediation-orchestrator/README.md#install-with-plain-helm),
[bootstrap chart](../../charts/remediation-orchestrator-bootstrap/README.md)). Helmfile
keeps reading the charts from `charts/` in its checkout. These packages do not change
what the [quick starts](../../README.md#install-the-stack) install.

If you have a bundle directory instead of the packages, pull a chart's package out of it
with ORAS. The chart layer carries its file name, `<chart>-<version>.tgz`:

```sh
# Write the application chart's package to ./charts-out.
run_oras pull --oci-layout "$bundle@$chart_digest" -o "$PWD/charts-out"
```
