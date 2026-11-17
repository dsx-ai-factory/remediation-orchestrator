# Troubleshoot artifacts

Use this page when building, signing, publishing, or deploying an artifact fails. The
rows follow that order. For install or sync failures, refer to
[Troubleshooting](troubleshooting.md). Find the symptom in the first column, then apply
the fix:

| Symptom | Cause and fix |
| --- | --- |
| The image bundle fails in a C compiler or linker step | The image build lacks a Linux toolchain for one architecture ([Toolchain and architecture](../../../docs/docs/deployment/images.md#toolchain-and-architecture)) |
| `ls` cannot find an output that Bazel built | `bazel info bazel-bin` ran with different flags or in a different module than the build. Run both with the same flags from the same directory |
| `ls` cannot find a bundle, its `.digest`, or its `.provenance.json` | The build reused remote cache results and did not download the outputs. This affects targets without the `no-remote-cache` tag, such as `@nro_helm//:charts_bundle` built from the application source root. There, `--config=ci` sets `--remote_download_outputs=minimal`. Build again with `--remote_download_outputs=toplevel` |
| `nro_oci_attest <bundle>:` or `nro_oci_publish <bundle>:` followed by `<flag or variable> is not accepted: this target signs its own provenance statement` | Remove the flag or unset the `COSIGN_*` variable that the message names ([nro_oci_attest](../reference/bazel-rules.md#nro_oci_attest)) |
| The digest in `the statement's subject is the bundle root sha256:<digest>` (signing target) or `signing the provenance of bundle root sha256:<digest>` (publish target with `--sign`) differs from `$root` | The run built a different bundle. With `--config=stamp`, a new build time causes this ([one-run signing](artifacts-publish.md#sign-and-publish-in-one-run)). Without stamping, changed flags or sources cause the mismatch. After an intended rebuild, rerun [Set the bundle variables](artifacts-build.md#set-the-bundle-variables) and verify against the new `$index`. Otherwise, discard any Sigstore bundle Cosign wrote and rerun with the original build flags |
| `nro_oci_publish <bundle>:` followed by `--sign needs Cosign's --bundle <path> after --`, `give Cosign's --bundle only once after --`, `arguments after -- go to cosign attest-blob and need --sign`, or `cosign attest-blob exited 0 but did not write <path>` | Pass `--sign`, then `--`, then Cosign's arguments with one `--bundle <path>`. A Cosign run that writes no bundle, such as one with `--help`, publishes nothing ([Sign and publish in one run](artifacts-publish.md#sign-and-publish-in-one-run)) |
| Cosign rejects the OIDC token or its issuer | The Sigstore deployment you sign with does not trust that issuer, or the token lacks the audience or claims it needs. Use a supported issuer or your own Sigstore deployment |
| `verify-blob-attestation` rejects a signature you just made | Pass the root index blob `$index`, not `index.json`, and pass `--type slsaprovenance1`. For the service-free policy, add `--insecure-ignore-tlog` |
| `nro_oci_publish <bundle>: --registry is required without <flag>` | Pass `--registry`, or pass `--chart-prefix` and, for a bundle with an image, `--image-repository` |
| `nro_oci_publish <bundle>: the charts do not share one version` | The bundle's charts have different versions, so there is no default image or bundle tag. For a bundle with an image, pass `--image-tag`. With `--bundle-repository`, also pass `--bundle-tag` for the root index |
| `nro_oci_publish <bundle>: oras resolve <reference> failed` | The registry refused or failed the lookup. A missing login is one cause. Sign in with `oras login` or pass `--registry-config`. A missing tag is not an error |
| `nro_oci_publish <bundle>: nothing was published; these tags hold other digests` | Each listed tag already names other content. For an image or bundle tag, pass another `--image-tag` or `--bundle-tag`. A chart's tag is its chart version, so publish a new chart version or use another `--chart-prefix`. `--force` overwrites the listed tags; never use it on a published release version ([Publish with Bazel](artifacts-publish.md#publish-with-bazel)) |
| `nro_oci_publish <bundle>: oras cp to <reference> failed` | The registry refused a push, and the run stopped there. Fix the cause, then [recover the partial publish](#recover-a-partial-publish) |
| `nro_oci_publish <bundle>: <reference> resolves to <digest> after the copy, not <digest>` | Another publisher changed the tag, or the registry altered the manifest. The conflict check is not a lock ([Order and conflicts](../reference/bazel-rules.md#order-and-conflicts)). Stop the other publisher before deciding whether to overwrite with `--force`, then [recover the partial publish](#recover-a-partial-publish) |
| `oras cp --from-oci-layout <layout>@<digest>` copies one `application/octet-stream` blob | The layout's `index.json` does not list that digest. Copy from the Bazel-built directory, an extracted archive of it, or a registry |
| Helm reports that the reference is not a chart, or a container runtime cannot pull the bundle | The reference names the root index. Copy the chart or the image child to its own repository and use that reference |
| `helm pull` or `helm template` cannot find the chart version | Check that the repository holds the chart manifest under the chart's [version tag](artifacts-publish.md#copy-a-chart-for-helm). Pass the exact original version, with `+`, to `--version`. `--devel` has no effect on an explicit version or range |
| Pods fail to pull the NRO image | Set `image.repository` to the repository the cluster pulls the NRO image from. For an image bundle's chart, keep the preset digest or use that bundle's `image_digest`. For a chart-only bundle, use the separately published NRO image's digest |
| `image requires exactly one of image.tag or image.digest` | Set exactly one of `image.tag` or `image.digest`. If both are empty, set the separately published NRO image's digest. If an image bundle's chart has both set, remove your tag to keep its preset digest. To deploy another image by tag, set `image.digest: ""` |

## Recover a partial publish

A publish run that stops at a failed push keeps its completed pushes. It attempts no
later destination and writes no summary. How you finish depends on the build.

For the same unstamped build, rerun the command. Tags that already match print
`unchanged`.

For a stamped build, do not rebuild, because a new build time changes the image digest.
Instead, copy the remaining children with ORAS
([Copy the whole bundle](artifacts-publish.md#copy-the-whole-bundle)) from that run's
layout. After a CI job, copy them from its `nro-bundle.tar`
([Move a bundle to another machine](artifacts-move.md)).

## Next steps

- Return to the task list: [Build and consume artifacts](artifacts.md).
- Install or sync failures: [Troubleshooting](troubleshooting.md).
