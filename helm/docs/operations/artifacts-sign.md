# Sign and verify provenance

Sign a bundle's provenance statement and verify the signature. Signing is optional. First
define the tool functions and `out_dir` in [Before you start](artifacts.md#before-you-start)
and run [Set the bundle variables](artifacts-build.md#set-the-bundle-variables).

## Sign the bundle provenance

The provenance statement, `<target>.provenance.json`, lists the bundle's inputs and their
digests. Its one subject is the bundle digest. The statement is unsigned until you sign it.
Signing records who vouches for it, but it adds no claim. The statement names no Git commit
or release and claims no Supply-chain Levels for Software Artifacts (SLSA) level
([Provenance statement](../reference/bundle-format.md#provenance-statement)).

Run the bundle's signing target ([What you can build](artifacts.md#what-you-can-build))
with `bazel run`, the flags you built with, and one of the signing methods below. The
examples sign the chart-only bundle from the Helm module root. Cosign writes the signed
statement to a JSON file, the Sigstore bundle, at `$sigstore`.

### What the signing target does

The target runs the pinned `cosign attest-blob` on the bundle's statement with your
arguments and returns Cosign's exit status. It rejects the flags and `COSIGN_*` variables
that [managed options](../reference/bazel-rules.md#nro_oci_attest) lists, which change
what or how it signs. It adds only
`--statement` with the bundle's statement. It adds no other flag, not even `--yes`.

Pass `--bundle "$sigstore"` to save the signed statement as a Sigstore bundle. Its
`.sigstore.json` name keeps anyone from mistaking it for the OCI bundle. Keep this file
outside Bazel's output directories and outside the checkout. Relative paths start from
the directory where you run `bazel run`.

Before Cosign starts, the target checks the statement's subject. It then prints
`the statement's subject is the bundle root sha256:<digest>; running cosign attest-blob`
to standard error. That digest equals `$root` only if the run built the same bundle, with
the same flags and unchanged sources since you last ran
[Set the bundle variables](artifacts-build.md#set-the-bundle-variables). After an intended
rebuild, run that section again. The Helm module root defines no `stamp` config, so for a
`--config=stamp` image bundle, use
[Sign and publish in one run](artifacts-publish.md#sign-and-publish-in-one-run).

Cosign exits 0 for `--help` too, and the target prints nothing after Cosign, so a zero
status alone does not show a signature.
[Verify the provenance signature](#verify-the-provenance-signature) before you rely on it.

### Sign with a key file

Use an existing Cosign key pair, or create one outside the checkout. Cosign asks for a
password for the private key:

```sh
# Create cosign.key and cosign.pub in a directory of your own.
mkdir -p "$HOME/.nro-signing"
run_cosign generate-key-pair --output-key-prefix "$HOME/.nro-signing/cosign"
# The private key that signs and the public key that verifiers trust.
key="$HOME/.nro-signing/cosign.key"
pubkey="$HOME/.nro-signing/cosign.pub"
```

Set `COSIGN_PASSWORD` in your environment from your secret store, not on the command
line.

With Cosign's default signing configuration, signing also records the signature in
Sigstore's public transparency log. That entry is permanent and can disclose the public
key, the time, and data derived from the statement, such as target names. `--yes` answers
Cosign's upload prompt but does not skip the upload. To sign without the log, use
[Sign without network services](#sign-without-network-services) instead. Otherwise, run:

```sh
# Sign and record the signature in the public transparency log.
bazel run //:charts_bundle_attest -- --bundle "$sigstore" --key "$key"
```

### Sign with a KMS key

`--key` also accepts a cloud key management service (KMS) URI: `awskms://`, `gcpkms://`,
`azurekms://`, or `hashivault://`. Cosign uses the provider's credentials from your
environment. Signing needs network access to the KMS. The same transparency log default
applies. Set `key` to your key URI, sign, and export the public key:

```sh
key="gcpkms://projects/<project>/locations/<location>/keyRings/<ring>/cryptoKeys/<key>/cryptoKeyVersions/<version>"
# Sign with the KMS key.
bazel run //:charts_bundle_attest -- --bundle "$sigstore" --key "$key"
# Export the public key that verifiers trust.
mkdir -p "$HOME/.nro-signing"
pubkey="$HOME/.nro-signing/cosign.pub"
run_cosign public-key --key "$key" --outfile "$pubkey"
```

### Sign keyless with an OIDC identity

Without `--key`, Cosign uses keyless signing. Fulcio issues a short-lived certificate for
your OpenID Connect (OIDC) identity. By default, Cosign records the signature in Rekor,
Sigstore's public transparency log. The certificate and the log entry name the identity,
such as your email address or a CI workflow, publicly and permanently. On a workstation,
Cosign opens a browser to sign in.

In CI, issue an OIDC ID token for the audience `sigstore`. Save it in a file that only the
job can read. Pass the file path to `--identity-token`, not the token itself. Other
processes can read command lines, and logs can record them:

```sh
# The file that holds the job's OIDC ID token, readable only by the job.
token_file="<path to the token file>"
# --yes consents to Cosign's prompts, which a job cannot answer.
bazel run //:charts_bundle_attest -- \
  --bundle "$sigstore" --identity-token "$token_file" --yes
```

The public Sigstore service accepts only the issuers listed in
[OIDC usage in Fulcio](https://docs.sigstore.dev/certificate_authority/oidc-in-fulcio/),
with the claims each issuer needs. For example, a GitHub Actions job needs
`permissions: id-token: write`. Its certificates name the issuer
`https://token.actions.githubusercontent.com` and the identity
`https://github.com/<owner>/<repo>/.github/workflows/<file>@refs/heads/<branch>`.

A self-hosted issuer, such as your own GitLab instance, needs its own Sigstore deployment.
Sign with that deployment's `--signing-config` and `--trusted-root`. Give verifiers the
exact identity and issuer you sign with. Keyless signing needs network access to the
Sigstore services, and to the issuer unless the job already holds its ID token.

### Sign without network services

A service-free signing configuration names no Sigstore services, so Cosign signs with
your key file and contacts nothing. First set `key` and `pubkey` with the first block of
[Sign with a key file](#sign-with-a-key-file), but skip its signing command. Then create
the configuration and sign:

```sh
# A signing configuration with no transparency log, certificate authority, or
# timestamp service.
run_cosign signing-config create --out "$out_dir/offline-signing-config.json"
bazel run //:charts_bundle_attest -- \
  --bundle "$sigstore" --key "$key" \
  --signing-config "$out_dir/offline-signing-config.json"
```

`--tlog-upload=false` alone does not make the pinned Cosign sign offline, so use the
service-free configuration.

This policy trades public evidence for privacy. No log entry or trusted timestamp exists,
so verifiers must pass `--insecure-ignore-tlog`. A valid signature then shows only that
the key holder signed the statement, at an unknown time. If the key leaks, no public record
shows what it signed. You distribute, rotate, and revoke the public key yourself. Use this
policy deliberately and only with a key file. Never verify keyless signatures this way.

## Verify the provenance signature

Verify against `$index`, the root index blob that
[Set the bundle variables](artifacts-build.md#set-the-bundle-variables) sets. The layout's
`index.json` is not the statement's subject, so verification against it fails.

With a key, set `pubkey` to the signer's public key, as the signing examples do. A
verifier on another machine gets that key through a channel it trusts, never from the
files it verifies. A KMS key URI also works in place of the file. Verify the signature:

```sh
# Verify a signature made with a key and Cosign's default signing configuration.
run_cosign verify-blob-attestation --type slsaprovenance1 \
  --bundle "$sigstore" --key "$pubkey" "$index"
```

For a keyless signature, require the exact identity and issuer you recorded:

```sh
# The exact identity and issuer recorded at signing; these are a GitHub Actions job's.
expected_identity="https://github.com/<owner>/<repo>/.github/workflows/<file>@refs/heads/<branch>"
expected_issuer="https://token.actions.githubusercontent.com"
# Verify a keyless signature; use exact values, not the regular-expression flags.
run_cosign verify-blob-attestation --type slsaprovenance1 --bundle "$sigstore" \
  --certificate-identity "$expected_identity" \
  --certificate-oidc-issuer "$expected_issuer" "$index"
```

For the service-free key policy only, add `--insecure-ignore-tlog`:

```sh
# Verify a signature made with the service-free signing configuration.
run_cosign verify-blob-attestation --type slsaprovenance1 --insecure-ignore-tlog \
  --bundle "$sigstore" --key "$pubkey" "$index"
```

`--type slsaprovenance1` is required, because Cosign's default type, `custom`, does not
match the statement. To verify a logged or keyless signature, Cosign reads Sigstore's
trust root. That needs network access unless you pass a trusted root file with
`--trusted-root`.

A certificate inside the Sigstore bundle is not trusted on its own. Its chain must validate
against the trusted root of the Sigstore deployment you approve, and it must name the exact
identity and issuer you require.

A successful verification shows that the trusted signer signed a statement whose subject
is the root index blob you passed. That blob lists the digest of every chart and image
child, so the signature covers those digests. Verification does not read or rehash the
children. Copying a child with ORAS checks its blobs against their digests. Verification
also does not make the statement's declarations true.

## Next steps

- Push the signed bundle: [Publish artifacts to a registry](artifacts-publish.md).
- Verify on a machine without Bazel: [Move a bundle to another machine](artifacts-move.md).
