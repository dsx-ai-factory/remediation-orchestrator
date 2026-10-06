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
	"errors"
	"fmt"
	"strings"
	"text/template"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	defaultScreeningOSName = "maestro-screening"

	// defaultScreeningRootFsLabel is the root filesystem label of Ubuntu cloud
	// images, the image family the screening template is written for.
	defaultScreeningRootFsLabel = "cloudimg-rootfs"

	// screeningImageShaPrefixLen is how many hex characters of the image
	// digest go into the operating system name. Eight is enough to tell
	// image generations apart within one hall while keeping names short.
	screeningImageShaPrefixLen = 8

	// defaultScreeningSyncTimeout is how long a hall gets to pull the image
	// and report Synced before the reconciler gives up on it. Image downloads
	// are the slow part, so this is generous.
	defaultScreeningSyncTimeout = 30 * time.Minute

	// defaultScreeningPollInterval spaces the status reads while waiting.
	// A sync takes minutes, so anything faster only adds NICo load.
	defaultScreeningPollInterval = 30 * time.Second

	// defaultScreeningReconcileInterval is how often the reconciler reruns.
	// Halls change rarely, so hourly catches a new hall or a drifted
	// definition without listing every hall's definitions all day.
	defaultScreeningReconcileInterval = time.Hour

	// maxScreeningUserDataBytes is NICo's cap on userData, measured on the
	// re-serialized document; the rendered template is a few hundred bytes,
	// so the check guards against a malformed CA key rather than real growth.
	maxScreeningUserDataBytes = 32768
)

var screeningImageAuthTypes = map[string]bool{"basic": true, "bearer": true, "token": true}

// screeningImageDigestLengths maps the digest algorithms NICo accepts for
// imageSha to their hex length. A digest is validated in full here because
// NICo only rejects a truncated one at create time, with an error that does
// not point back at config.
var screeningImageDigestLengths = map[string]int{"sha256": 64, "sha512": 128}

// ScreeningImageConfig is the [modules.nico.screening_image] table.
type ScreeningImageConfig struct {
	// OSName is the base of the NICo operating system name; the image digest
	// prefix is appended. Defaults to maestro-screening.
	OSName string `toml:"os_name"`
	// ImageURL and ImageSha identify the image the hall's site controller
	// downloads. Both are immutable on a NICo operating system, so a new
	// image means a new object.
	ImageURL string `toml:"image_url"`
	ImageSha string `toml:"image_sha"`
	// RootFsLabel is the root filesystem label inside the image. Defaults to
	// cloudimg-rootfs, the label every Ubuntu cloud image carries, which is
	// the image contract the rest of the screening template assumes; set it
	// only for an image built differently.
	RootFsLabel string `toml:"root_fs_label"`
	// ImageAuthType is how the site controller authenticates to the image
	// store: basic, bearer or token, matching NICo's imageAuthType. Leave
	// both auth fields unset for an unauthenticated store.
	ImageAuthType string `toml:"image_auth_type"`
	// ImageAuthTokenPath points at a file holding the image store
	// credential, re-read when the object is created, so a rotated token is
	// picked up without a restart and never sits inline in TOML.
	ImageAuthTokenPath string `toml:"image_auth_token_path"`
	// SyncTimeout bounds how long the reconciler waits for a hall's site to
	// report the operating system Synced before giving up on that hall.
	// Defaults to 30m.
	SyncTimeout time.Duration `toml:"sync_timeout"`
	// PollInterval is how often the reconciler re-reads the sync status while
	// waiting. Defaults to 30s.
	PollInterval time.Duration `toml:"poll_interval"`
	// ReconcileInterval is how often the reconciler reruns to pick up new
	// halls or a definition that drifted. Defaults to 1h.
	ReconcileInterval time.Duration `toml:"reconcile_interval"`
}

// configured reports whether nico has a screening image to register as an
// operating system in its data halls. It says nothing about whether screen
// testing itself is on; that is the presence of the screentest module's
// config. Deployments without the image never touch NICo operating system
// definitions.
func (c ScreeningImageConfig) configured() bool {
	return c.ImageURL != "" || c.ImageSha != ""
}

func (c ScreeningImageConfig) baseName() string {
	if c.OSName == "" {
		return defaultScreeningOSName
	}
	return c.OSName
}

func (c ScreeningImageConfig) rootFsLabel() string {
	if c.RootFsLabel == "" {
		return defaultScreeningRootFsLabel
	}
	return c.RootFsLabel
}

func (c ScreeningImageConfig) syncTimeout() time.Duration {
	if c.SyncTimeout == 0 {
		return defaultScreeningSyncTimeout
	}
	return c.SyncTimeout
}

func (c ScreeningImageConfig) pollInterval() time.Duration {
	if c.PollInterval == 0 {
		return defaultScreeningPollInterval
	}
	return c.PollInterval
}

func (c ScreeningImageConfig) reconcileInterval() time.Duration {
	if c.ReconcileInterval == 0 {
		return defaultScreeningReconcileInterval
	}
	return c.ReconcileInterval
}

func (c ScreeningImageConfig) validate() error {
	if !c.configured() {
		if c.OSName != "" || c.RootFsLabel != "" || c.ImageAuthType != "" || c.ImageAuthTokenPath != "" || c.SyncTimeout != 0 || c.PollInterval != 0 || c.ReconcileInterval != 0 {
			return errors.New("screening_image: image_url and image_sha are required when other fields are set")
		}
		return nil
	}
	if c.ImageURL == "" || c.ImageSha == "" {
		return errors.New("screening_image: image_url and image_sha must be set together")
	}
	if _, err := parseScreeningImageDigest(c.ImageSha); err != nil {
		return fmt.Errorf("screening_image.image_sha: %w", err)
	}
	if strings.ContainsAny(c.baseName(), " /") {
		return fmt.Errorf("screening_image.os_name %q must not contain spaces or slashes", c.baseName())
	}
	if (c.ImageAuthType == "") != (c.ImageAuthTokenPath == "") {
		return errors.New("screening_image: image_auth_type and image_auth_token_path must be set together")
	}
	if c.ImageAuthType != "" && !screeningImageAuthTypes[c.ImageAuthType] {
		return fmt.Errorf("screening_image.image_auth_type %q must be one of basic, bearer, token", c.ImageAuthType)
	}
	return c.validateTiming()
}

// validateTiming runs after TOML decoding, so a malformed duration has
// already been rejected by the parser; what is left is sign and ordering.
func (c ScreeningImageConfig) validateTiming() error {
	if c.SyncTimeout < 0 {
		return fmt.Errorf("screening_image.sync_timeout %s must be positive", c.SyncTimeout)
	}
	if c.PollInterval < 0 {
		return fmt.Errorf("screening_image.poll_interval %s must be positive", c.PollInterval)
	}
	if c.ReconcileInterval < 0 {
		return fmt.Errorf("screening_image.reconcile_interval %s must be positive", c.ReconcileInterval)
	}
	if c.pollInterval() > c.syncTimeout() {
		return fmt.Errorf("screening_image.poll_interval %s must not exceed sync_timeout %s", c.pollInterval(), c.syncTimeout())
	}
	return nil
}

// parseScreeningImageDigest normalises the configured imageSha so the same
// image always yields the same object name however the digest was typed, and
// rejects a truncated value here because NICo would only reject it at create
// time, with an error that does not point back at config.
func parseScreeningImageDigest(imageSha string) (string, error) {
	algorithm, digest := "", strings.ToLower(strings.TrimSpace(imageSha))
	if i := strings.LastIndex(digest, ":"); i >= 0 {
		algorithm, digest = digest[:i], digest[i+1:]
	}
	if !isHexDigest(digest) {
		return "", fmt.Errorf("digest %q is not hexadecimal", imageSha)
	}
	if algorithm != "" {
		want, ok := screeningImageDigestLengths[algorithm]
		if !ok {
			return "", fmt.Errorf("digest %q uses unsupported algorithm %q", imageSha, algorithm)
		}
		if len(digest) != want {
			return "", fmt.Errorf("digest %q has %d hex characters, %s needs %d", imageSha, len(digest), algorithm, want)
		}
		return digest, nil
	}
	for _, want := range screeningImageDigestLengths {
		if len(digest) == want {
			return digest, nil
		}
	}
	return "", fmt.Errorf("digest %q has %d hex characters, want a full sha256 or sha512 digest", imageSha, len(digest))
}

// osNamePrefix is what the reconciler lists by: every image generation ever
// registered in a hall's NICo shares it, whatever digest follows. Each hall
// runs its own NICo, so the name carries no hall label; NICo's per-tenant
// uniqueness only applies within one instance.
func (c ScreeningImageConfig) osNamePrefix() string {
	return c.baseName() + "-"
}

// osName carries the image digest because imageUrl and imageSha are immutable
// on a NICo operating system: a new image needs a new object, and the digest
// is what keeps the two from colliding under NICo's per-tenant name rule.
func (c ScreeningImageConfig) osName() (string, error) {
	digest, err := parseScreeningImageDigest(c.ImageSha)
	if err != nil {
		return "", err
	}
	return c.osNamePrefix() + digest[:screeningImageShaPrefixLen], nil
}

// isOSName requires exactly one digest after the prefix because a bare
// HasPrefix check would also claim an unrelated object whose name happens to
// extend ours, which matters once objects are listed for cleanup.
func (c ScreeningImageConfig) isOSName(name string) bool {
	rest, ok := strings.CutPrefix(name, c.osNamePrefix())
	return ok && len(rest) == screeningImageShaPrefixLen && isHexDigest(rest)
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

// screeningUserDataTemplate is the cloud-init document every screening
// instance boots with.
//
// The users list deliberately omits "default": a screening node is reachable
// only as maestro with a certificate, so the image's stock user (and any key
// it might carry) is never created.
//
// TrustedUserCAKeys alone would let any certificate the CA issues log in as
// maestro. The Vault role behind it is restricted to user certificates for the
// single principal maestro, so the CA cannot mint a certificate for another
// login; the trust is as narrow as the role.
//
// The trust is written as an sshd_config.d drop-in rather than appended to
// sshd_config, because write_files is declarative and stays correct if
// cloud-init re-applies it. Ubuntu cloud images include that directory by
// default. An image without the Include directive would ignore the drop-in
// and boot with no CA trust, so the runcmd asserts the directive is present
// and fails loudly instead of patching sshd_config: a wrong image should show
// up in the cloud-init log, not as an unexplained SSH refusal later.
//
// The image contract is an Ubuntu cloud image (see the cloudimg-rootfs root
// filesystem label), where the unit is ssh. Recent releases socket-activate
// it, so the service may not be running at first boot; try-reload-or-restart
// applies the new config when it is and is a no-op when it is not, without
// guessing at other unit names.
var screeningUserDataTemplate = template.Must(template.New("screening-user-data").Parse(`#cloud-config
users:
  - name: maestro
    shell: /bin/bash
    lock_passwd: true
    sudo: ALL=(ALL) NOPASSWD:ALL
write_files:
  - path: /etc/ssh/ca.pub
    permissions: "0644"
    content: |
      {{.CAPublicKey}}
  - path: /etc/ssh/sshd_config.d/50-maestro-screening-ca.conf
    permissions: "0644"
    content: |
      TrustedUserCAKeys /etc/ssh/ca.pub
runcmd:
  - "grep -q '^Include /etc/ssh/sshd_config.d/\\*\\.conf' /etc/ssh/sshd_config || { echo 'screening image contract violated, sshd_config lacks Include /etc/ssh/sshd_config.d/*.conf, CA trust not installed' >&2; exit 1; }"
  - "systemctl try-reload-or-restart ssh"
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
