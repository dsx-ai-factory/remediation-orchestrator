// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"text/template"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	defaultScreeningOSName = "maestro-screening"

	// screeningImageShaPrefixLen is how many hex characters of the ISO digest
	// and of the content hash go into the operating system name. Eight of
	// each is enough to tell image generations and definition contents apart
	// within one hall while keeping names short.
	screeningImageShaPrefixLen = 8

	// defaultScreeningReconcileInterval is how often the reconciler reruns.
	// Halls change rarely, so hourly catches a new hall or a drifted
	// definition without listing every hall's definitions all day.
	defaultScreeningReconcileInterval = time.Hour

	// maxScreeningUserDataBytes is the cap the image pipeline documents for
	// the user data its installer merges. The rendered document is a few
	// hundred bytes, so the check guards against a malformed CA key rather
	// than real growth.
	maxScreeningUserDataBytes = 32768

	// sha256HexLen is the length of a bare sha256 digest in hex.
	sha256HexLen = 64
)

// ScreeningImageConfig is the [modules.nico.screening_image] table.
type ScreeningImageConfig struct {
	// OSName is the base of the NICo operating system name; the ISO digest
	// prefix is appended. Defaults to maestro-screening.
	OSName string `toml:"os_name"`
	// ManifestURL is the image pipeline's manifest.json for one image
	// version. It names the kernel, initrd, installer command line and ISO
	// digest the definition is built from, so a new image is a new manifest
	// URL. The image store serves it over https without a token.
	ManifestURL string `toml:"manifest_url"`
	// ReconcileInterval is how often the reconciler reruns to pick up new
	// halls or a definition that drifted. Defaults to 1h.
	ReconcileInterval time.Duration `toml:"reconcile_interval"`
}

// configured reports whether nico has a screening image to register as an
// operating system in its data halls. It says nothing about whether screen
// testing itself is on; that is the presence of the screentest module's
// config. Deployments without the image never touch NICo operating system
// definitions.
func (c *ScreeningImageConfig) configured() bool {
	return c.ManifestURL != ""
}

func (c *ScreeningImageConfig) baseName() string {
	if c.OSName == "" {
		return defaultScreeningOSName
	}
	return c.OSName
}

func (c *ScreeningImageConfig) reconcileInterval() time.Duration {
	if c.ReconcileInterval == 0 {
		return defaultScreeningReconcileInterval
	}
	return c.ReconcileInterval
}

func (c *ScreeningImageConfig) validate() error {
	if !c.configured() {
		if c.OSName != "" || c.ReconcileInterval != 0 {
			return errors.New("screening_image: manifest_url is required when other fields are set")
		}
		return nil
	}
	if err := validateScreeningStoreURL(c.ManifestURL); err != nil {
		return fmt.Errorf("screening_image.manifest_url: %w", err)
	}
	if strings.ContainsAny(c.baseName(), " /") {
		return fmt.Errorf("screening_image.os_name %q must not contain spaces or slashes", c.baseName())
	}
	if c.ReconcileInterval < 0 {
		return fmt.Errorf("screening_image.reconcile_interval %s must be positive", c.ReconcileInterval)
	}
	return nil
}

// validateScreeningURL accepts only an absolute http or https URL without
// whitespace or credentials. These URLs end up on a kernel command line and
// in an iPXE script, where a space splits the argument and a relative URL
// has no base, and both are logged and kept in workflow history, where a
// credential would outlive its rotation.
func validateScreeningURL(raw string) error {
	if raw == "" {
		return errors.New("a URL is required")
	}
	if strings.ContainsAny(raw, " \t\r\n") {
		return fmt.Errorf("%q must not contain whitespace", raw)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%q is not a URL: %w", raw, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%q must be an absolute http or https URL", raw)
	}
	if u.User != nil {
		return fmt.Errorf("%q must not carry credentials", raw)
	}
	return rejectIPXESyntax(raw)
}

// validateScreeningStoreURL is validateScreeningURL plus https: the manifest,
// kernel and initrd are fetched without any checksum the fetcher can verify,
// so the transport is the only integrity check they get.
func validateScreeningStoreURL(raw string) error {
	if err := validateScreeningURL(raw); err != nil {
		return err
	}
	if !strings.HasPrefix(raw, "https://") {
		return fmt.Errorf("%q must start with https://, nothing else checks what the store serves", raw)
	}
	return nil
}

// rejectIPXESyntax keeps iPXE's own syntax out of values that land on a
// script line. iPXE splits the line on whitespace, expands ${...} anywhere in
// a token, treats a lone ";", "||" or "&&" as a command separator and a token
// starting with "#" as a comment that drops the rest of the line, so any of
// them would boot something other than what the manifest describes or lose
// the user data argument without a trace.
func rejectIPXESyntax(s string) error {
	for _, token := range []string{"${", "||", "&&"} {
		if strings.Contains(s, token) {
			return fmt.Errorf("%q must not contain the iPXE token %q", s, token)
		}
	}
	for _, field := range strings.Fields(s) {
		if field == ";" || strings.HasPrefix(field, "#") {
			return fmt.Errorf("%q must not contain the iPXE token %q", s, field)
		}
	}
	return nil
}

// parseScreeningSha256 normalises a digest read from the manifest: lowercase,
// an optional sha256: prefix, exactly 64 hex characters. A truncated digest
// would still make a plausible object name, so it is rejected here, where the
// error can point at the manifest field.
func parseScreeningSha256(raw string) (string, error) {
	digest := strings.ToLower(strings.TrimSpace(raw))
	digest = strings.TrimPrefix(digest, "sha256:")
	if !isHexDigest(digest) {
		return "", fmt.Errorf("digest %q is not hexadecimal", raw)
	}
	if len(digest) != sha256HexLen {
		return "", fmt.Errorf("digest %q has %d hex characters, sha256 needs %d", raw, len(digest), sha256HexLen)
	}
	return digest, nil
}

// osNamePrefix is what every image generation ever registered in a hall's
// NICo shares, whatever digest follows. Each hall runs its own NICo, so the
// name carries no hall label; NICo's per-tenant uniqueness only applies
// within one instance.
func (c *ScreeningImageConfig) osNamePrefix() string {
	return c.baseName() + "-"
}

// screeningOSName names a definition after what it boots: the ISO digest, so
// a person can tell image generations apart, then a hash of the rendered
// boot script and user data, so any change to those is a new object. A
// definition is never changed in place, since a claim may be mid-install
// from it, and NICo's per-tenant name rule would otherwise leave a changed
// user data URL or a rotated CA key silently unregistered under the old
// name. The reconciler and the create activity both derive the name from the
// same inputs, so neither reads config for it. The digest is expected
// validated; a short one is used whole rather than panicking in a workflow.
func screeningOSName(prefix, isoSha256, bootScript, userData string) string {
	digest := strings.ToLower(isoSha256)
	if len(digest) > screeningImageShaPrefixLen {
		digest = digest[:screeningImageShaPrefixLen]
	}
	content := sha256.Sum256([]byte(bootScript + "\x00" + userData))
	return prefix + digest + "-" + hex.EncodeToString(content[:])[:screeningImageShaPrefixLen]
}

// isOSName requires exactly the two digests after the prefix because a bare
// HasPrefix check would also claim an unrelated object whose name happens to
// extend ours, which matters once objects are listed for cleanup.
func (c *ScreeningImageConfig) isOSName(name string) bool {
	rest, ok := strings.CutPrefix(name, c.osNamePrefix())
	if !ok || len(rest) != 2*screeningImageShaPrefixLen+1 || rest[screeningImageShaPrefixLen] != '-' {
		return false
	}
	return isHexDigest(rest[:screeningImageShaPrefixLen]) && isHexDigest(rest[screeningImageShaPrefixLen+1:])
}

// isHexDigest accepts either case and leaves length to its callers, which
// each have a different expectation for it.
func isHexDigest(s string) bool {
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return true
}

// screeningBootScriptTemplate is the iPXE script a screening definition boots
// with. NICo hands it to a node on its first boot only, so the installer runs
// once and later boots come from the installed disk. The node fetches the
// kernel and initrd straight from the image store; the installer then pulls
// the ISO named by url= in the manifest's command line.
//
// TODO: switch to NICo's templated iPXE definitions, which carry the kernel
// and initrd as artifacts the site caches, once the tenant REST API exposes
// them; today it offers only the raw script.
//
// initrd= names the initrd for the kernel's EFI stub, which is how a kernel
// booted by iPXE under UEFI finds it when the firmware offers no initrd media
// protocol. The name is the one iPXE gives the image, the last element of the
// URL path, so the two are derived from the same field and cannot drift.
var screeningBootScriptTemplate = template.Must(template.New("screening-ipxe").Parse(`#!ipxe
kernel {{.KernelURL}} initrd={{.InitrdName}} {{.Cmdline}} {{.UserDataKey}}={{.UserDataSource}}
initrd {{.InitrdURL}}
boot
`))

// screeningUserDataSource is where the installer fetches the instance's user
// data, under the command line key the manifest names. NICo's PXE service
// runs its own iPXE prologue before every definition's script and sets
// tenant-cloudinit-url to the serving site's cloud-init prefix, trailing
// slash included; appending user-data follows the NoCloud convention NICo's
// own templates use. iPXE expands the variable at boot, so one definition
// serves every site and nothing is configured per deployment. The token is
// the one place iPXE syntax belongs in the script, which is why it is a
// constant here and not a value the guards see.
const screeningUserDataSource = "${tenant-cloudinit-url}user-data"

// renderScreeningBootScript builds the iPXE script from the manifest. The
// manifest is re-validated here because it arrives through workflow
// arguments, and an argument recorded by an older worker is the one place it
// can bypass the parser.
func renderScreeningBootScript(manifest *ScreeningImageManifest) (string, error) {
	if err := manifest.validate(); err != nil {
		return "", fmt.Errorf("screening image manifest: %w", err)
	}
	var buf bytes.Buffer
	err := screeningBootScriptTemplate.Execute(&buf, struct {
		KernelURL, InitrdURL, InitrdName, Cmdline, UserDataKey, UserDataSource string
	}{manifest.KernelURL, manifest.InitrdURL, manifest.initrdName(), manifest.InstallerCmdline, manifest.UserDataKey, screeningUserDataSource})
	if err != nil {
		return "", fmt.Errorf("render screening boot script: %w", err)
	}
	return buf.String(), nil
}

// screeningUserDataTemplate is the cloud-config the installer merges into the
// installed system's first boot. The image already bakes the login user, the
// sshd drop-in and the CA keys its build fetched into /etc/ssh/maestro_ca.pub,
// so the document only appends the CA key read from Vault when the definition
// was created, which covers an image built before the current CA. Append, not
// replace, or the baked keys would go; a second sshd drop-in would be ignored
// because sshd keeps the first TrustedUserCAKeys it reads. The content starts
// with an empty line so the key lands on its own line even if the baked file
// lacks a trailing newline.
var screeningUserDataTemplate = template.Must(template.New("screening-user-data").Parse(`#cloud-config
write_files:
  - path: /etc/ssh/maestro_ca.pub
    append: true
    permissions: "0644"
    content: |

      {{.CAPublicKey}}
`))

// renderScreeningUserData parses the CA key rather than pattern matching it:
// a key sshd cannot read would produce an instance nobody can log into, and
// this is the last point where that is cheap to catch.
func renderScreeningUserData(caPublicKey string) (string, error) {
	key := strings.TrimSpace(caPublicKey)
	if key == "" {
		return "", errors.New("ca public key is required")
	}
	if strings.ContainsAny(key, "\r\n") {
		return "", errors.New("ca public key must be a single line")
	}
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(key))
	if err != nil {
		return "", fmt.Errorf("ca public key %q is not an OpenSSH public key: %w", truncate([]byte(key), 32), err)
	}
	if _, isCert := pub.(*ssh.Certificate); isCert {
		return "", errors.New("ca public key must be a public key, not a certificate")
	}
	// ParseAuthorizedKey tolerates an options prefix, a trailing comment and
	// unusual separators that sshd rejects in TrustedUserCAKeys, so the file
	// gets the canonical "type base64" form of the parsed key, never the input.
	key = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	var buf bytes.Buffer
	if err := screeningUserDataTemplate.Execute(&buf, struct{ CAPublicKey string }{key}); err != nil {
		return "", fmt.Errorf("render screening user data: %w", err)
	}
	if buf.Len() > maxScreeningUserDataBytes {
		return "", fmt.Errorf("screening user data is %d bytes, over the %d byte limit", buf.Len(), maxScreeningUserDataBytes)
	}
	return buf.String(), nil
}
