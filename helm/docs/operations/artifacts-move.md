# Move a bundle to another machine

Moving is optional. A bundle is a directory of regular files. First
[locate the outputs](artifacts-build.md#locate-the-outputs) and
[set the bundle variables](artifacts-build.md#set-the-bundle-variables). Archive the
bundle with its digest file and provenance statement:

```sh
# Archive the bundle directory, its digest file, and its provenance statement.
name="$(basename "$bundle")"
tar -C "$(dirname "$bundle")" -cf "$PWD/nro-bundle.tar" \
  "$name" "$name.digest" "$name.provenance.json"
```

If you signed the bundle, send the Sigstore bundle, `$sigstore` (`<bundle>.sigstore.json`),
as its own file next to the archive.

The other machine needs no Bazel and no checkout. While it still has network access,
install these tools from their entries in
[`bazel/tools.lock.json`](../../bazel/tools.lock.json), as
[Install native tools](../reference/tools.md#install-native-tools) describes:

- ORAS, to read and copy the bundle.
- jq, to set the bundle variables.
- Helm, if you use the charts.
- Cosign, if you verify signatures.

An entry of kind `file`, such as jq or Cosign, is already a binary. Make it executable; do
not unpack it. For a logged or keyless signature, also bring the trusted root of the
Sigstore deployment you approve, for Cosign's `--trusted-root`.

In a new shell on that machine, in the directory that holds the archive, define the
installed-tool functions from [Before you start](artifacts.md#before-you-start). Then
extract the archive and point `bundle` at the extracted directory:

```sh
# Extract the archive and select the bundle; use charts_with_image_bundle for the image
# bundle.
mkdir -p "$PWD/received"
tar -C "$PWD/received" -xf "$PWD/nro-bundle.tar"
bundle="$PWD/received/charts_bundle"
```

Then run [Set the bundle variables](artifacts-build.md#set-the-bundle-variables)
unchanged. Its `sigstore` is the Sigstore bundle next to the archive.

For a signature made with a key, put the signer's public key at `$pubkey`. Get the key
from a channel you trust, not from the archive:

```sh
# The signer's public key, installed from a channel you trust.
pubkey="$HOME/.nro-trusted/cosign.pub"
```

For a keyless signature, get the expected identity and issuer from that trusted channel
instead.

To publish, run `run_oras login` and follow
[Copy the whole bundle](artifacts-publish.md#copy-the-whole-bundle). Those ORAS commands
work unchanged in this shell.
[Verify the provenance signature](artifacts-sign.md#verify-the-provenance-signature) needs
no registry. For offline checks of logged or keyless signatures, add
`--trusted-root <the trusted root file>`. Bazel publish targets still need a source
checkout.
