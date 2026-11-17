# Bundle and provenance formats

Use this page when you inspect a bundle's layout or check its provenance statement. An
[nro_oci_bundle](bazel-rules.md#nro_oci_bundle) target writes an OCI image layout and an
unsigned provenance statement about it. Here, *bundle* means this OCI bundle, and
*Sigstore bundle* means the file that Cosign writes with `--bundle`. The bundle digest is
the digest of the root index.

## OCI bundle format

An `nro_oci_bundle` layout has these parts:

- **Root index:** an OCI image index that lists the charts in `charts` order, then the
  image. Media type `application/vnd.oci.image.index.v1+json`, with `artifactType`
  `application/vnd.nvidia.nro.bundle.v1`.
- **Chart child:** the descriptor of the unchanged chart manifest, without a platform.
  Media type `application/vnd.oci.image.manifest.v1+json` and `artifactType`
  `application/vnd.cncf.helm.config.v1+json`. Annotations:
  `com.nvidia.nro.bundle.role: chart`, `org.opencontainers.image.title` (chart name),
  and `org.opencontainers.image.version` (chart version).
- **Image child:** the image root's media type, digest, and size, with its
  `artifactType` and platform when the image layout's `index.json` gives them. The media
  type is an OCI type, or a Docker manifest list or v2 manifest type. Annotation:
  `com.nvidia.nro.bundle.role: image`. The rule copies the image's manifests, configs,
  and layers unchanged, so the child digest is the original image digest.
- **`index.json`:** the root index descriptor first, then every child descriptor.
  Listing the children lets `oras cp --from-oci-layout <layout>@<child digest>` copy a
  child with its graph. ORAS treats an unlisted digest as a plain blob. Read the bundle
  digest from the `.digest` file.
- **`blobs/sha256/`:** every blob the root index reaches, as regular files. The rule
  checks each blob against its descriptor's sha256 digest and size.

Helm reads a chart child after you copy it to its own repository. Container runtimes read
the image child after the same step. Neither reads the root index.

The rule adds no signatures, software bills of materials, or attestations, and looks up
no registry referrers. It copies unchanged any content that the image root already
reaches, such as attestation manifests in an image index. The layout holds no image other
than the one that `image` names. The provenance statement and any Sigstore bundle are
separate files, so neither changes the bundle digest.

## Provenance statement

Every `nro_oci_bundle` writes `<name>.provenance.json`, an unsigned
[in-toto Statement v1](https://github.com/in-toto/attestation/blob/main/spec/v1/statement.md)
with a [SLSA provenance v1](https://slsa.dev/spec/v1.0/provenance) predicate, as compact
JSON with a fixed key order:

| Field | Value |
| --- | --- |
| `_type` | `https://in-toto.io/Statement/v1` |
| `subject` | One entry, for the bundle |
| `predicateType` | `https://slsa.dev/provenance/v1` |
| `predicate.buildDefinition.buildType` | `urn:nvidia:nro:oci-bundle:v1` |
| `predicate.buildDefinition.externalParameters` | The target labels and the image acquisition |
| `predicate.buildDefinition.resolvedDependencies` | One entry per chart in `charts` order, then the image |
| `predicate.runDetails.builder.id` | `urn:nvidia:nro:bazel:nro_oci_bundle` |

Three fields need more detail than the table gives:

- **`subject`:** `name` is the bundle target's label and `digest.sha256` the bundle
  digest without `sha256:`.
- **`externalParameters`:** `bundle` is the bundle target's label and `charts` the chart
  targets' labels in `charts` order. Only a bundle with an image has `image`, with
  `target`, the image target's label, and `acquisition`, the `image_acquisition` value.
- **`resolvedDependencies`:** each entry has `name` (the target's label),
  `digest.sha256`, `mediaType`, and `annotations`, the child's descriptor annotations in
  the root index.

Labels have no configuration or output path: `//pkg:name` for a target in the main
repository, and `@@<canonical repository name>//pkg:name` otherwise. When a `charts` or
`image` entry is an `alias`, the statement records the label of the target that the alias
points to.

The digests are observed: the action takes each one from the descriptors it validated
while it copied the blobs. The BUILD file declares `acquisition`, and the build does not
check that it is true. The build type and builder ID name this bundle assembly procedure.
They do not identify an authenticated build service or claim a SLSA Build level.

The statement records no Git revision, release, time, host, user, path, or CI URL, so it
does not tie the bundle to a source revision. A stamped chart can carry its source commit
in a `Chart.yaml` annotation ([nro_helm_package](bazel-rules.md#nro_helm_package)), but
the statement does not check it. It lists only the inputs of the assembly, not chart
source files or toolchains. It is not a software bill of materials.

Two builds from the same inputs write the same bytes.

[nro_oci_attest](bazel-rules.md#nro_oci_attest) signs the statement. A verifier checks it
against the root index blob, whose digest is the subject.

## Next steps

- Sign and verify the statement:
  [Sign the bundle provenance](../operations/artifacts-sign.md#sign-the-bundle-provenance).
- Copy a bundle child to a registry:
  [Publish artifacts to a registry](../operations/artifacts-publish.md#copy-a-chart-for-helm).
