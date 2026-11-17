# Move a bundle to another machine

Use this page to take a bundle to a machine that has no Bazel and no checkout, and to
publish or verify it there. Moving is optional. A bundle is a directory of regular files,
so an ordinary archive carries it. Follow these steps in order.

## 1. Archive the bundle

First [locate the outputs](artifacts-build.md#locate-the-outputs) and
[set the bundle variables](artifacts-build.md#set-the-bundle-variables). Archive the
bundle with its digest file and provenance statement into `$out_dir`
([Before you start](artifacts.md#before-you-start)):

```sh
# Archive the bundle directory, its digest file, and its provenance statement.
name="$(basename "$bundle")"
tar -C "$(dirname "$bundle")" -cf "$out_dir/nro-bundle.tar" \
  "$name" "$name.digest" "$name.provenance.json"
```

If you signed the bundle, send the Sigstore bundle, `$sigstore` (`<bundle>.sigstore.json`),
as its own file next to the archive.

## 2. Install the tools on the other machine

The other machine needs no Bazel and no checkout. While it still has network access,
install these tools from their entries in
[`bazel/tools.lock.json`](../../bazel/tools.lock.json), as
[Install native tools](../reference/tools.md#install-native-tools) describes:

- ORAS, to read and copy the bundle.
- jq, to set the bundle variables.
- Helm, if you use the charts.
- Cosign, if you verify signatures.

An entry of kind `file`, such as jq or Cosign, is already a binary, so make it executable
instead of unpacking it. For a logged or keyless signature, also bring the trusted root
of the Sigstore deployment you approve. Cosign reads it through `--trusted-root`.

## 3. Extract the bundle and set the variables

In a new shell on that machine, define the installed-tool functions and `out_dir` from
[Before you start](artifacts.md#before-you-start). Put the archive and any Sigstore bundle
in `$out_dir`. Then extract the archive and point `bundle` at the extracted directory:

```sh
# Extract the archive and select the bundle; use charts_with_image_bundle for the image
# bundle.
mkdir -p "$out_dir/received"
tar -C "$out_dir/received" -xf "$out_dir/nro-bundle.tar"
bundle="$out_dir/received/charts_bundle"
```

Then run [Set the bundle variables](artifacts-build.md#set-the-bundle-variables)
unchanged. It sets `sigstore` to the Sigstore bundle in `$out_dir`.

## 4. Install the trusted key

For a signature made with a key, put the signer's public key at `$pubkey`. Get the key
from a channel you trust, not from the archive:

```sh
# The signer's public key, installed from a channel you trust.
pubkey="$HOME/.nro-trusted/cosign.pub"
```

For a keyless signature, get the expected identity and issuer from that trusted channel
instead.

## Next steps

- Publish: run `run_oras login <registry>` and follow
  [Copy the whole bundle](artifacts-publish.md#copy-the-whole-bundle). Those ORAS commands
  work unchanged in this shell. Bazel publish targets still need a source checkout.
- Verify: [Verify the provenance signature](artifacts-sign.md#verify-the-provenance-signature)
  needs no registry. For offline checks of logged or keyless signatures, add
  `--trusted-root <the trusted root file>`.
