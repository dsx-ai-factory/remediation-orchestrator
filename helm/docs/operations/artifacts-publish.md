# Publish artifacts to a registry

Publish a bundle with its Bazel publish target, or copy its children one at a time with
ORAS. Run these commands only against repositories that you are allowed to change.

First define the tool functions and `out_dir` in
[Before you start](artifacts.md#before-you-start). Then sign in to the registry with ORAS.
The publish targets and the ORAS commands below read the same credentials:

```sh
# Sign in to your registry.
run_oras login registry.example.com
```

## Publish with Bazel

Run a bundle's publish target ([What you can build](artifacts.md#what-you-can-build))
with `bazel run` and the flags you built with. It pushes the image and charts in one run
with the pinned ORAS. With `--registry registry.example.com/team`, a run pushes these
children of the bundle:

- The image index to `registry.example.com/team/remediation-orchestrator:<version tag>`,
  where the version is the one both charts share. A chart-only bundle pushes no image.
- Each chart to `registry.example.com/team/charts/<chart name>:<version tag>`, where Helm
  finds it.

A version tag is the chart version with `+` changed to `_`, as OCI registries require.

Publish a release version once, and never overwrite it. A new release stamp changes the
image digest, so the next publish is refused unless you pass `--force`. That flag would
replace the charts under the same version. Prefer a registry repository with immutable
tags. Keep the charts of `//:charts_bundle` out of that repository, because they carry
the source `x.y.z` without a digest.

The commands below run from the application source root, where the tool functions need
`tools=@nro_helm//tools` ([Before you start](artifacts.md#before-you-start)). Print the
plan before you publish:

```sh
# Print each digest and destination; contacts no registry.
bazel run //:charts_with_image_bundle_publish -- \
  --registry registry.example.com/team --dry-run
# Push the image, then both charts, and record what was pushed.
bazel run //:charts_with_image_bundle_publish -- \
  --registry registry.example.com/team --summary-json "$out_dir/publish-summary.json"
# Read the published chart version from the summary, then show the chart metadata
# from the registry.
chart_version="$(run_jq -r '.charts[] | select(.name == "remediation-orchestrator")
  | .version' "$out_dir/publish-summary.json")"
run_helm show chart \
  oci://registry.example.com/team/charts/remediation-orchestrator --version "$chart_version"
```

Each destination prints a line with its kind, reference, digest, and status. The status
is `pushed`, `unchanged` when the tag already holds the same digest, or `overwritten`.
A rerun of the same build leaves matching tags unchanged. When a tag holds another digest,
the run lists every such tag and pushes nothing. Add `--force` to overwrite them.

The conflict check is not a lock. Run one publisher per version at a time, or use your
registry's immutable-tag policy
([Order and conflicts](../reference/bazel-rules.md#order-and-conflicts)).

Add `--bundle-repository registry.example.com/team/nro-bundle` to also push the root
index, as [Copy the whole bundle](#copy-the-whole-bundle) does.
[Runtime flags](../reference/bazel-rules.md#runtime-flags) lists every other flag, and
[Summary JSON](../reference/bazel-rules.md#summary-json) describes the summary.

## Sign and publish in one run

To sign a `--config=stamp` build, add `--sign`. The run signs the provenance first, then
publishes the bundle it signed. Each `bazel run --config=stamp` writes a new build time
into the NRO binary, so it can build a different bundle. Separate signing and publish runs
could sign one bundle and publish another.

A run that is refused for tag conflicts has already signed. With the default signing
configuration, it has also written a transparency-log entry. So before you add `--sign`,
print the destinations with `--dry-run` and check their tags.

In the command below, the second `--` ends the launcher's own flags. The arguments after
it go to `cosign attest-blob`, as for the
[signing target](artifacts-sign.md#what-the-signing-target-does). They must include
`--bundle`. First set `key` as in
[Sign with a key file](artifacts-sign.md#sign-with-a-key-file), then run from the
application source root:

```sh
# Sign with a key file, then publish the same stamped bundle. Cosign writes the
# Sigstore bundle to $out_dir, outside the checkout.
bazel run //:charts_with_image_bundle_publish --config=stamp -- \
  --registry registry.example.com/team --summary-json "$out_dir/publish-summary.json" \
  --sign -- --bundle "$out_dir/charts_with_image_bundle.sigstore.json" --key "$key"
```

A refused Cosign argument or a failed signing stops the run before it contacts a
registry. The summary's `root` field is the signed subject. To verify, point `bundle` at
the bundle that this run built, without building in between:

```sh
# The stamped bundle's output path, from the application source root.
bin="$(bazel info bazel-bin --config=stamp)"
bundle="$bin/charts_with_image_bundle"
```

Then run [Set the bundle variables](artifacts-build.md#set-the-bundle-variables), which
also sets `sigstore` to the Sigstore bundle above. Check that `$root` is the signed
subject:

```sh
# Prints the digest when the summary's root equals the bundle digest.
[ "$(run_jq -r .root "$out_dir/publish-summary.json")" = "$root" ] && echo "signed $root"
```

Finally, [verify the provenance signature](artifacts-sign.md#verify-the-provenance-signature).

## Publish from CI

A CI job first signs in with the job's registry token on standard input. It then runs the
publish target. The launcher accepts no passwords, so its ORAS reads that login from the
job's Docker configuration file.

Before you add a CI job, plan for these limits of the GitHub Actions and GitLab CI jobs
that follow:

- Run one publishing job per version at a time. The GitLab job's `resource_group`
  serializes such jobs. The GitHub job's concurrency group covers one ref only, so do not
  publish the same version from two refs at once.
- Both jobs keep the Sigstore bundle and the signed root index even when publishing fails
  partway. A stamped rerun builds another bundle, so it cannot recreate them.
- A failed job also keeps the bundle layout as `nro-bundle.tar`, from which you can copy
  the remaining children ([Move a bundle to another machine](artifacts-move.md)).
- The `nro-bundle.tar` archive holds the whole image index for both architectures.
  Check its actual size against the job's artifact size limit. If the archive exceeds
  that limit, publish a new release version instead of reusing the failed one,
  because a stamped rebuild changes the image digest.

The following GitHub Actions job signs keyless with the job's OIDC identity, which needs
`id-token: write`. It publishes to GitHub Container Registry with `GITHUB_TOKEN`:

<details>
<summary>GitHub Actions job that signs and publishes the image bundle</summary>

```yaml
jobs:
  publish:
    runs-on: ubuntu-24.04
    permissions:
      contents: read
      packages: write
      id-token: write
    concurrency: publish-${{ github.ref }}
    steps:
      - uses: actions/checkout@11bd71901bbe5b1630ceea73d27597364c9af683 # v4.2.2
        with:
          fetch-depth: 0
          persist-credentials: false
      - name: Sign in to ghcr.io
        env:
          GITHUB_TOKEN: ${{ secrets.GITHUB_TOKEN }}
        run: |
          printf '%s' "$GITHUB_TOKEN" | bazel run @nro_helm//tools:oras -- \
            login ghcr.io -u "$GITHUB_ACTOR" --password-stdin
      - name: Sign and publish
        run: |
          bazel run //:charts_with_image_bundle_publish --config=stamp -- \
            --registry "ghcr.io/${GITHUB_REPOSITORY_OWNER,,}" \
            --summary-json "$PWD/publish-summary.json" \
            --sign -- --bundle "$PWD/charts_with_image_bundle.sigstore.json" --yes
      - name: Keep the bundle layout
        if: failure()
        run: |
          bin="$(bazel info bazel-bin --config=stamp)"
          bundle="$bin/charts_with_image_bundle"
          name="$(basename "$bundle")"
          tar -C "$(dirname "$bundle")" -cf "$PWD/nro-bundle.tar" \
            "$name" "$name.digest" "$name.provenance.json"
      - name: Keep the signed root index
        if: always()
        run: |
          bin="$(bazel info bazel-bin --config=stamp)"
          root="$(cat "$bin/charts_with_image_bundle.digest")"
          cp "$bin/charts_with_image_bundle/blobs/sha256/${root#sha256:}" \
            "$PWD/nro-bundle-root.json"
      - uses: actions/upload-artifact@ea165f8d65b6e75b540449e92b4886f43607fa02 # v4.6.2
        if: always()
        with:
          name: nro-publish
          path: |
            publish-summary.json
            charts_with_image_bundle.sigstore.json
            nro-bundle-root.json
            nro-bundle.tar
```

</details>

`fetch-depth: 0` fetches the release tags that `--config=stamp` reads. Without them, the
charts and image get digest versions. Cosign reads the job's OIDC token from the Actions
environment, and `--yes` answers its prompts. The `,,` lowercases the owner, because
GitHub Container Registry repository names are lowercase. After you download the
artifacts, set `sigstore` and `index` to the downloaded Sigstore bundle and
`nro-bundle-root.json`. Then
[verify the provenance signature](artifacts-sign.md#verify-the-provenance-signature).

The following GitLab.com CI job signs keyless with an ID token, which Cosign reads from
`SIGSTORE_ID_TOKEN`. It publishes to the project's container registry with the job's
registry credentials:

<details>
<summary>GitLab CI job that signs and publishes the image bundle</summary>

```yaml
publish-nro:
  image: <an image with Bazelisk and the image-build toolchains>
  resource_group: publish-nro
  id_tokens:
    SIGSTORE_ID_TOKEN:
      aud: sigstore
  script:
    - printf '%s' "$CI_REGISTRY_PASSWORD" | bazel run @nro_helm//tools:oras --
        login "$CI_REGISTRY" -u "$CI_REGISTRY_USER" --password-stdin
    - bazel run //:charts_with_image_bundle_publish --config=stamp --
        --registry "$CI_REGISTRY_IMAGE"
        --summary-json "$CI_PROJECT_DIR/publish-summary.json"
        --sign -- --bundle "$CI_PROJECT_DIR/charts_with_image_bundle.sigstore.json" --yes
  after_script:
    - bin="$(bazel info bazel-bin --config=stamp)"
    - root="$(cat "$bin/charts_with_image_bundle.digest")"
    - cp "$bin/charts_with_image_bundle/blobs/sha256/${root#sha256:}"
        "$CI_PROJECT_DIR/nro-bundle-root.json"
    - bundle="$bin/charts_with_image_bundle"
    - name="$(basename "$bundle")"
    - if [ "$CI_JOB_STATUS" = failed ]; then
        tar -C "$(dirname "$bundle")" -cf "$CI_PROJECT_DIR/nro-bundle.tar"
        "$name" "$name.digest" "$name.provenance.json"; fi
  artifacts:
    when: always
    paths:
      - publish-summary.json
      - charts_with_image_bundle.sigstore.json
      - nro-bundle-root.json
      - nro-bundle.tar
```

</details>

On a self-hosted GitLab instance, add `--signing-config` and `--trusted-root` for your
own Sigstore deployment after `--sign --`. To publish without signing, drop
`--sign -- ...` from either job.

Both jobs write their files into the checkout, which
[Before you start](artifacts.md#before-you-start) otherwise advises against. Each job
writes them only after its one stamped build, so they cannot change that build's version.

## Copy the whole bundle

Set `bundle` and the [bundle variables](artifacts-build.md#set-the-bundle-variables) first.
The ORAS copies on this page use them. Copy the root index and every blob it reaches,
including the whole image index when the bundle has one:

```sh
# Copy the complete bundle under one tag.
run_oras cp --from-oci-layout "$bundle@$root" \
  registry.example.com/team/nro-bundle:1.0.0
```

The registry must accept OCI image indexes with an `artifactType`. To use a chart or the
image, copy that child to its own repository. Copy it by digest from the registry copy,
or from the local layout as the next sections show.

## Copy a chart for Helm

Helm expects the repository's last path component to be the chart name, and `helm push`
enforces this rule. The registry tag uses the chart version with `+` changed to `_`,
while Helm's `--version` takes the original value. For example, `1.2.3+build.1` uses tag
`1.2.3_build.1` and `--version '1.2.3+build.1'`.

Pass Helm the exact `$chart_version` from
[Set the bundle variables](artifacts-build.md#set-the-bundle-variables), including any
pre-release suffix such as `-<hex>`. With `--version`, Helm ignores `--devel`.
Without `--version`, Helm picks the highest SemVer, which is not always the latest build,
and it skips pre-releases unless you pass `--devel`.

Copy the application chart under its version tag, then read it back with Helm:

```sh
# Copy the application chart under its version tag.
run_oras cp --from-oci-layout "$bundle@$chart_digest" \
  "registry.example.com/team/charts/remediation-orchestrator:${chart_version//+/_}"
# Show the chart metadata from the registry, with the original version.
run_helm show chart \
  oci://registry.example.com/team/charts/remediation-orchestrator --version "$chart_version"
```

When the copy succeeds, the copied manifest digest equals `chart_digest`. Helm reads the
credentials that `oras login` stored in the Docker configuration file. If you did not
sign in with `oras login`, sign in with `helm registry login`. To copy the bootstrap
chart the same way, select `remediation-orchestrator-bootstrap` instead.

## Copy the image for the cluster

A chart-only bundle has no image, and its `image_digest` is empty. For that bundle,
[build and publish your image](../../../docs/docs/deployment/images.md#build-and-publish-your-image) separately. For an
image bundle, copy its image index with both architectures to the repository that your
cluster pulls from:

```sh
# Copy the NRO image index and both platform images.
run_oras cp --from-oci-layout "$bundle@$image_digest" \
  registry.example.com/team/remediation-orchestrator:1.0.0
```

A chart from the image bundle already sets `image.digest` to this image. Your values for
the application chart need only the repository:

```yaml
image:
  repository: registry.example.com/team/remediation-orchestrator
```

For a chart from `//:charts_bundle`, set the repository and digest of the separately
published NRO image:

```yaml
image:
  repository: registry.example.com/team/remediation-orchestrator
  tag: ""
  digest: sha256:<image digest>
```

To deploy another image by tag with an image bundle's chart, set `image.digest: ""`
beside `image.tag`. The chart accepts only one of them.

Use the same image for the bootstrap chart. With Helmfile, set the image in your state
file ([Write your state file](../quick-start/shared-k8s.md#4-write-your-state-file)). For a
private registry, configure pull credentials
([Create the namespace and Secrets](../quick-start/shared-k8s.md#3-create-the-namespace-and-secrets)).

These instructions do not import the bundle's image into a local container engine or
onto cluster nodes. For a local cluster, build and load the image as
[Build the NRO image](../quick-start/local-k8s.md#build-the-nro-image) describes.

## Next steps

- Check the provenance signature:
  [Verify the provenance signature](artifacts-sign.md#verify-the-provenance-signature).
- Install a published chart:
  [Install with plain Helm](../../charts/remediation-orchestrator/README.md#install-with-plain-helm).
