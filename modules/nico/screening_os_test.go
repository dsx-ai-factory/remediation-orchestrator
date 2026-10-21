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
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/temporal"
	"gopkg.in/yaml.v3"
)

const (
	testScreeningDigest      = "3fa85f64b1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8"
	testScreeningManifestURL = "https://images.example.com/screening/0.3.0/manifest.json"
	testScreeningKernelURL   = "https://images.example.com/screening/0.3.0/boot/vmlinuz"
	testScreeningInitrdURL   = "https://images.example.com/screening/0.3.0/boot/initrd"
	testScreeningCmdline     = "autoinstall fsck.mode=skip ip=dhcp url=https://images.example.com/screening/0.3.0/screening.iso"
	testScreeningUserDataKey = "screentest.userdata"
	// Throwaway ed25519 keys generated for this test; they sign nothing.
	testScreeningCACert = "ssh-ed25519-cert-v01@openssh.com AAAAIHNzaC1lZDI1NTE5LWNlcnQtdjAxQG9wZW5zc2guY29tAAAAINLCokgYpbqSPP6K4FQDSiLp0IXoZ/F1yztXrYtHAIV7AAAAIOsBswDRjitfi4orBBFkpOLMgoTghPJCHRH1onmrzV/vAAAAAAAAAAAAAAABAAAABHRlc3QAAAALAAAAB21hZXN0cm8AAAAAAAAAAP//////////AAAAAAAAAIIAAAAVcGVybWl0LVgxMS1mb3J3YXJkaW5nAAAAAAAAABdwZXJtaXQtYWdlbnQtZm9yd2FyZGluZwAAAAAAAAAWcGVybWl0LXBvcnQtZm9yd2FyZGluZwAAAAAAAAAKcGVybWl0LXB0eQAAAAAAAAAOcGVybWl0LXVzZXItcmMAAAAAAAAAAAAAADMAAAALc3NoLWVkMjU1MTkAAAAgQnR05RmAcz04DZpbBI0hb6qqOtK/4wqneLswWWdv/wgAAABTAAAAC3NzaC1lZDI1NTE5AAAAQEHZFxROVtcdsQrpzLTgeA82TQYVyfg+5MTNaQuUG32SR2Yq5rMgO6JfTAxAeAUiRlnQ5XTdh6qC8DmZCiuUZgE="
	testScreeningCAKey  = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPhqkJNSTsK5057OO8rtgF+/bZIF8n2eEJncq0m7mMdY maestro-screening-ca"
)

var (
	testScreeningKernelSha = strings.Repeat("ab", 32)
	testScreeningInitrdSha = strings.Repeat("cd", 32)
)

func screeningImage() ScreeningImageConfig {
	return ScreeningImageConfig{ManifestURL: testScreeningManifestURL}
}

// screeningConfig is validConfig with a screening image, the Vault SSH table
// the definition's CA key comes from and, since the reconciler dedupes its
// halls by site, a site on every hall.
func screeningConfig() ModuleConfig {
	cfg := validConfig()
	cfg.ScreeningImage = screeningImage()
	ssh := validSSHConfig()
	cfg.SSH = &ssh
	for i := range cfg.DataHalls {
		cfg.DataHalls[i].SiteID = testScreeningSiteID
	}
	return cfg
}

// testScreeningManifest is the parsed form of the fixture manifest the
// manifest tests publish, so the create and reconciler tests share one image.
func testScreeningManifest() *ScreeningImageManifest {
	return &ScreeningImageManifest{
		ISOSha256:        testScreeningDigest,
		KernelURL:        testScreeningKernelURL,
		KernelSha256:     testScreeningKernelSha,
		InitrdURL:        testScreeningInitrdURL,
		InitrdSha256:     testScreeningInitrdSha,
		InstallerCmdline: testScreeningCmdline,
		UserDataKey:      testScreeningUserDataKey,
	}
}

func TestParseScreeningSha256(t *testing.T) {
	for name, tc := range map[string]struct {
		sha     string
		want    string
		wantErr string
	}{
		"bare":                 {sha: testScreeningDigest, want: testScreeningDigest},
		"prefixed":             {sha: "sha256:" + testScreeningDigest, want: testScreeningDigest},
		"uppercase normalized": {sha: "SHA256:" + strings.ToUpper(testScreeningDigest), want: testScreeningDigest},
		"surrounding space":    {sha: "  " + testScreeningDigest + " ", want: testScreeningDigest},
		"truncated":            {sha: "3fa85f64", wantErr: "sha256 needs 64"},
		"sha512 length":        {sha: strings.Repeat("ab", 64), wantErr: "sha256 needs 64"},
		"not hex":              {sha: strings.Repeat("zz", 32), wantErr: "not hexadecimal"},
		"empty":                {sha: "", wantErr: "sha256 needs 64"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := parseScreeningSha256(tc.sha)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("parseScreeningSha256(%q) error = %v, want containing %q", tc.sha, err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("parseScreeningSha256(%q) = (%q, %v), want %q", tc.sha, got, err, tc.want)
			}
		})
	}
}

func TestScreeningOSName(t *testing.T) {
	img := screeningImage()
	script := mustRenderBootScript(t, testScreeningManifest())
	userData := mustRenderUserData(t, testScreeningCAKey)
	got := screeningOSName(img.osNamePrefix(), testScreeningDigest, script, userData)
	rolled := testScreeningManifest()
	rolled.InstallerCmdline += " quiet"
	// The ISO digest leads so a person can tell image generations apart, and
	// the content hash follows so any change to what the definition boots is
	// a new object; the family check must accept the result.
	if !strings.HasPrefix(got, "maestro-screening-3fa85f64-") || !img.isOSName(got) {
		t.Fatalf("screeningOSName = %q, want maestro-screening-3fa85f64-<8 hex>", got)
	}
	if again := screeningOSName(img.osNamePrefix(), testScreeningDigest, script, userData); again != got {
		t.Fatalf("name must be deterministic, got %q then %q", got, again)
	}
	// The delimiter keeps the two documents apart in the hash: without it,
	// moving a character across the boundary would leave the name unchanged.
	if screeningOSName(img.osNamePrefix(), testScreeningDigest, "a", "bc") == screeningOSName(img.osNamePrefix(), testScreeningDigest, "ab", "c") {
		t.Fatal("name must change when content moves between the boot script and the user data")
	}
	for name, other := range map[string]string{
		"new image":           screeningOSName(img.osNamePrefix(), strings.Repeat("0", 64), script, userData),
		"new command line":    screeningOSName(img.osNamePrefix(), testScreeningDigest, mustRenderBootScript(t, rolled), userData),
		"rotated ca key":      screeningOSName(img.osNamePrefix(), testScreeningDigest, script, "#cloud-config\n"),
		"different base name": screeningOSName("screening-", testScreeningDigest, script, userData),
	} {
		if other == got {
			t.Errorf("%s must yield a new name, got %q twice", name, got)
		}
	}
	if upper := screeningOSName(img.osNamePrefix(), strings.ToUpper(testScreeningDigest), script, userData); upper != got {
		t.Fatalf("the digest must be lowercased, got %q and %q", got, upper)
	}
	// The workflow calls this on arguments it did not validate.
	if short := screeningOSName("maestro-screening-", "abc", script, userData); !strings.HasPrefix(short, "maestro-screening-abc-") {
		t.Fatalf("a short digest must be used whole rather than panic, got %q", short)
	}
}

// wantNonRetryable and wantRetryable pin the retry class of an activity error,
// since a wrong class either loops on a bad argument or gives up on a blip.
func wantNonRetryable(t *testing.T, err error) {
	t.Helper()
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || !appErr.NonRetryable() {
		t.Fatalf("error = %v, want a non-retryable application error", err)
	}
}

func wantRetryable(t *testing.T, err error) {
	t.Helper()
	var appErr *temporal.ApplicationError
	if err == nil || (errors.As(err, &appErr) && appErr.NonRetryable()) {
		t.Fatalf("error = %v, want a retryable error", err)
	}
}

func statusHandler(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }
}

func mustRenderBootScript(t *testing.T, manifest *ScreeningImageManifest) string {
	t.Helper()
	script, err := renderScreeningBootScript(manifest)
	if err != nil {
		t.Fatalf("renderScreeningBootScript: %v", err)
	}
	return script
}

func mustRenderUserData(t *testing.T, caPublicKey string) string {
	t.Helper()
	doc, err := renderScreeningUserData(caPublicKey)
	if err != nil {
		t.Fatalf("renderScreeningUserData: %v", err)
	}
	return doc
}

func TestScreeningImageDefaults(t *testing.T) {
	var empty ScreeningImageConfig
	if got := empty.baseName(); got != defaultScreeningOSName {
		t.Fatalf("baseName() = %q, want %q", got, defaultScreeningOSName)
	}
	if got := empty.reconcileInterval(); got != time.Hour {
		t.Fatalf("reconcileInterval() = %s, want 1h", got)
	}
	custom := ScreeningImageConfig{OSName: "custom", ReconcileInterval: 2 * time.Hour}
	if got := custom.baseName(); got != "custom" {
		t.Fatalf("baseName() = %q, want custom", got)
	}
	if got := custom.reconcileInterval(); got != 2*time.Hour {
		t.Fatalf("reconcileInterval() = %s, want 2h", got)
	}
}

func TestIsScreeningOSName(t *testing.T) {
	img := screeningImage()
	for name, tc := range map[string]struct {
		candidate string
		want      bool
	}{
		"exact family member":  {"maestro-screening-3fa85f64-0badc0de", true},
		"other image":          {"maestro-screening-00000000-0badc0de", true},
		"other content":        {"maestro-screening-3fa85f64-00000000", true},
		"uppercase digests":    {"maestro-screening-3FA85F64-0BADC0DE", true},
		"base name extended":   {"maestro-screening-extra-3fa85f64-0badc0de", false},
		"image digest only":    {"maestro-screening-3fa85f64", false},
		"short content hash":   {"maestro-screening-3fa85f64-0bad", false},
		"long content hash":    {"maestro-screening-3fa85f64-0badc0de01", false},
		"digests run together": {"maestro-screening-3fa85f640badc0de0", false},
		"non hex content hash": {"maestro-screening-3fa85f64-zzzzzzzz", false},
		"different base name":  {"screening-3fa85f64-0badc0de", false},
		"prefix only":          {"maestro-screening-", false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := img.isOSName(tc.candidate); got != tc.want {
				t.Fatalf("isOSName(%q) = %t, want %t", tc.candidate, got, tc.want)
			}
		})
	}
}

func TestValidateScreening(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate  func(c *ModuleConfig)
		wantErr string
	}{
		"disabled":                {mutate: func(c *ModuleConfig) { *c = validConfig() }},
		"full":                    {mutate: func(c *ModuleConfig) {}},
		"custom name":             {mutate: func(c *ModuleConfig) { c.ScreeningImage.OSName = "screening" }},
		"custom interval":         {mutate: func(c *ModuleConfig) { c.ScreeningImage.ReconcileInterval = 2 * time.Hour }},
		"stray name when off":     {mutate: func(c *ModuleConfig) { *c = validConfig(); c.ScreeningImage.OSName = "x" }, wantErr: "manifest_url is required"},
		"stray interval when off": {mutate: func(c *ModuleConfig) { *c = validConfig(); c.ScreeningImage.ReconcileInterval = time.Hour }, wantErr: "manifest_url is required"},
		"relative manifest url":   {mutate: func(c *ModuleConfig) { c.ScreeningImage.ManifestURL = "screening/manifest.json" }, wantErr: "manifest_url"},
		"manifest url with space": {mutate: func(c *ModuleConfig) { c.ScreeningImage.ManifestURL = "https://images.example.com/a b.json" }, wantErr: "must not contain whitespace"},
		"manifest url scheme":     {mutate: func(c *ModuleConfig) { c.ScreeningImage.ManifestURL = "ftp://images.example.com/manifest.json" }, wantErr: "absolute http or https URL"},
		"manifest url plain http": {mutate: func(c *ModuleConfig) { c.ScreeningImage.ManifestURL = "http://images.example.com/manifest.json" }, wantErr: "must start with https://"},
		"manifest url with credentials": {mutate: func(c *ModuleConfig) {
			c.ScreeningImage.ManifestURL = "https://user:token@images.example.com/manifest.json"
		}, wantErr: "must not carry credentials"},
		"manifest url bad escape":      {mutate: func(c *ModuleConfig) { c.ScreeningImage.ManifestURL = "https://images.example.com/%zz/manifest.json" }, wantErr: "is not a URL"},
		"manifest url with ipxe token": {mutate: func(c *ModuleConfig) { c.ScreeningImage.ManifestURL = "https://images.example.com/${v}/manifest.json" }, wantErr: "iPXE token"},
		"name with space":              {mutate: func(c *ModuleConfig) { c.ScreeningImage.OSName = "bad name" }, wantErr: "must not contain spaces or slashes"},
		"name with slash":              {mutate: func(c *ModuleConfig) { c.ScreeningImage.OSName = "a/b" }, wantErr: "must not contain spaces or slashes"},
		"negative reconcile interval":  {mutate: func(c *ModuleConfig) { c.ScreeningImage.ReconcileInterval = -time.Hour }, wantErr: "reconcile_interval -1h0m0s must be positive"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := screeningConfig()
			tc.mutate(&cfg)
			err := cfg.ScreeningImage.validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("validate() error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("validate() error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestValidateRunsScreeningChecks(t *testing.T) {
	if err := screeningConfig().Validate(); err != nil {
		t.Fatalf("Validate() with a full screening config = %v, want nil", err)
	}
	for name, tc := range map[string]struct {
		mutate  func(c *ModuleConfig)
		wantErr string
	}{
		"manifest url error surfaces": {mutate: func(c *ModuleConfig) { c.ScreeningImage.ManifestURL = "manifest.json" }, wantErr: "manifest_url"},
		"hall without site":           {mutate: func(c *ModuleConfig) { c.DataHalls[0].SiteID = "" }, wantErr: "data_halls[0].site_id is required when screening_image is configured"},
		"ssh table required":          {mutate: func(c *ModuleConfig) { c.SSH = nil }, wantErr: "screening_image requires [modules.nico.ssh]"},
		"rest disabled": {
			mutate: func(c *ModuleConfig) {
				c.DisableNICoREST = true
				c.DataHalls[0].AdminGRPCAddr = "localhost:9090"
				c.AdminGRPCAuthority = "nico"
				c.AdminClientCertPath, c.AdminClientKeyPath, c.AdminRootCAPath = "/c", "/k", "/ca"
			},
			wantErr: "screening_image requires NICo REST",
		},
		"site optional when off": {mutate: func(c *ModuleConfig) { *c = validConfig(); c.DataHalls[0].SiteID = "" }},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := screeningConfig()
			tc.mutate(&cfg)
			err := cfg.Validate()
			if tc.wantErr == "" && err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("Validate() = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestRenderScreeningBootScript(t *testing.T) {
	// Keep the literal: NICo hands this script to the node verbatim, and the
	// kernel line is the contract with the image's installer.
	const want = "#!ipxe\n" +
		"kernel " + testScreeningKernelURL + " initrd=initrd " + testScreeningCmdline + " " + testScreeningUserDataKey + "=${tenant-cloudinit-url}user-data\n" +
		"initrd " + testScreeningInitrdURL + "\n" +
		"boot\n"
	got, err := renderScreeningBootScript(testScreeningManifest())
	if err != nil {
		t.Fatalf("renderScreeningBootScript returned error: %v", err)
	}
	if got != want {
		t.Fatalf("boot script =\n%s\nwant\n%s", got, want)
	}

	t.Run("initrd name follows the url", func(t *testing.T) {
		m := testScreeningManifest()
		m.InitrdURL = "https://images.example.com/screening/0.3.0/boot/initrd.img?token=public"
		got, err := renderScreeningBootScript(m)
		if err != nil {
			t.Fatalf("renderScreeningBootScript returned error: %v", err)
		}
		if !strings.Contains(got, " initrd=initrd.img ") {
			t.Fatalf("initrd= must name the initrd image iPXE registers:\n%s", got)
		}
	})
	for name, tc := range map[string]struct {
		mutate  func(m *ScreeningImageManifest)
		wantErr string
	}{
		"nil manifest":                  {mutate: nil, wantErr: "manifest is required"},
		"kernel url missing":            {mutate: func(m *ScreeningImageManifest) { m.KernelURL = "" }, wantErr: "kernel url: a URL is required"},
		"kernel url relative":           {mutate: func(m *ScreeningImageManifest) { m.KernelURL = "boot/vmlinuz" }, wantErr: "kernel url"},
		"kernel url plain http":         {mutate: func(m *ScreeningImageManifest) { m.KernelURL = "http://images.example.com/boot/vmlinuz" }, wantErr: "must start with https://"},
		"initrd url without name":       {mutate: func(m *ScreeningImageManifest) { m.InitrdURL = "https://images.example.com/" }, wantErr: "initrd="},
		"multi-line command line":       {mutate: func(m *ScreeningImageManifest) { m.InstallerCmdline = "autoinstall\nquiet" }, wantErr: "single non-empty line"},
		"empty command line":            {mutate: func(m *ScreeningImageManifest) { m.InstallerCmdline = "" }, wantErr: "single non-empty line"},
		"command line with ipxe tokens": {mutate: func(m *ScreeningImageManifest) { m.InstallerCmdline = "autoinstall || shell" }, wantErr: "iPXE token"},
		"kernel url with variable":      {mutate: func(m *ScreeningImageManifest) { m.KernelURL = "https://images.example.com/${arch}/vmlinuz" }, wantErr: "iPXE token"},
		"command line with separator": {mutate: func(m *ScreeningImageManifest) {
			m.InstallerCmdline = "quiet ; chain https://images.example.com/x.ipxe"
		}, wantErr: "iPXE token"},
		"command line with comment":     {mutate: func(m *ScreeningImageManifest) { m.InstallerCmdline = "console=ttyS0 #debug" }, wantErr: "iPXE token"},
		"user data key opening comment": {mutate: func(m *ScreeningImageManifest) { m.UserDataKey = "#ds" }, wantErr: "iPXE token"},
		"user data key with equals":     {mutate: func(m *ScreeningImageManifest) { m.UserDataKey = "a=b" }, wantErr: "single command line token"},
		"truncated iso digest":          {mutate: func(m *ScreeningImageManifest) { m.ISOSha256 = "3fa85f64" }, wantErr: "iso sha256"},
	} {
		t.Run(name, func(t *testing.T) {
			var m *ScreeningImageManifest
			if tc.mutate != nil {
				m = testScreeningManifest()
				tc.mutate(m)
			}
			_, err := renderScreeningBootScript(m)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("renderScreeningBootScript error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestRenderScreeningUserData(t *testing.T) {
	doc, err := renderScreeningUserData("  " + testScreeningCAKey + "\n")
	if err != nil {
		t.Fatalf("renderScreeningUserData returned error: %v", err)
	}
	if !strings.HasPrefix(doc, "#cloud-config\n") {
		t.Fatalf("user data must start with the cloud-config header, got %q", doc[:min(len(doc), 40)])
	}
	// The image bakes the login user and the sshd trust; recreating either
	// here would fight the image, and a second drop-in would be ignored.
	for _, forbidden := range []string{"users:", "runcmd:", "sshd_config", "TrustedUserCAKeys"} {
		if strings.Contains(doc, forbidden) {
			t.Errorf("user data must not carry %q, the image owns it:\n%s", forbidden, doc)
		}
	}
	if len(doc) > maxScreeningUserDataBytes {
		t.Fatalf("user data is %d bytes, over the limit", len(doc))
	}
}

// TestRenderScreeningUserDataIsValidCloudConfig parses the document the way
// cloud-init will, so a YAML mistake shows up here and not as a node that
// trusts nothing.
func TestRenderScreeningUserDataIsValidCloudConfig(t *testing.T) {
	doc, err := renderScreeningUserData(testScreeningCAKey)
	if err != nil {
		t.Fatalf("renderScreeningUserData returned error: %v", err)
	}
	var parsed struct {
		WriteFiles []struct {
			Path        string `yaml:"path"`
			Append      bool   `yaml:"append"`
			Permissions string `yaml:"permissions"`
			Content     string `yaml:"content"`
		} `yaml:"write_files"`
	}
	decoder := yaml.NewDecoder(strings.NewReader(doc))
	decoder.KnownFields(true)
	if err := decoder.Decode(&parsed); err != nil {
		t.Fatalf("rendered user data is not valid cloud-config YAML: %v\n%s", err, doc)
	}
	if len(parsed.WriteFiles) != 1 {
		t.Fatalf("write_files = %+v, want exactly the CA key append", parsed.WriteFiles)
	}
	file := parsed.WriteFiles[0]
	if file.Path != "/etc/ssh/maestro_ca.pub" || !file.Append || file.Permissions != "0644" {
		t.Fatalf("write_files[0] = %+v", file)
	}
	// A leading newline keeps the key on its own line even if the baked file
	// does not end with one; the key itself must end the content.
	if file.Content != "\n"+testScreeningCAKeyCanonical()+"\n" {
		t.Fatalf("content = %q, want a blank line, the canonical key and a newline", file.Content)
	}
}

func TestRenderScreeningUserDataRejectsBadKeys(t *testing.T) {
	for name, key := range map[string]string{
		"empty":            "",
		"whitespace":       "   \n",
		"multi-line":       testScreeningCAKey + "\n" + testScreeningCAKey,
		"not a key":        "-----BEGIN CERTIFICATE-----",
		"prefix only":      "ssh-rsa notbase64",
		"truncated base64": testScreeningCAKey[:40],
		"certificate":      testScreeningCACert,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := renderScreeningUserData(key); err == nil {
				t.Fatalf("renderScreeningUserData(%q) returned nil error", key)
			}
		})
	}
}

// testScreeningCAKeyCanonical is the fixture key as sshd must see it: type and
// base64 only, no comment.
func testScreeningCAKeyCanonical() string {
	fields := strings.Fields(testScreeningCAKey)
	return fields[0] + " " + fields[1]
}

func TestRenderScreeningUserDataCanonicalisesKey(t *testing.T) {
	// An authorized_keys options prefix parses but sshd rejects it in
	// TrustedUserCAKeys; the rendered file must carry only the key itself.
	doc, err := renderScreeningUserData(`from="10.0.0.0/8",no-pty ` + testScreeningCAKey)
	if err != nil {
		t.Fatalf("renderScreeningUserData returned error: %v", err)
	}
	if strings.Contains(doc, "from=") || strings.Contains(doc, " maestro-screening-ca\n") {
		t.Fatalf("options prefix or comment leaked into user data:\n%s", doc)
	}
	if !strings.Contains(doc, "      "+testScreeningCAKeyCanonical()+"\n") {
		t.Fatalf("canonical key missing from user data:\n%s", doc)
	}
}
