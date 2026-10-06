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
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	testScreeningDigest   = "3fa85f64b1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8"
	testScreeningImageSha = "sha256:" + testScreeningDigest
	// Throwaway ed25519 keys generated for this test; they sign nothing.
	testScreeningCACert = "ssh-ed25519-cert-v01@openssh.com AAAAIHNzaC1lZDI1NTE5LWNlcnQtdjAxQG9wZW5zc2guY29tAAAAINLCokgYpbqSPP6K4FQDSiLp0IXoZ/F1yztXrYtHAIV7AAAAIOsBswDRjitfi4orBBFkpOLMgoTghPJCHRH1onmrzV/vAAAAAAAAAAAAAAABAAAABHRlc3QAAAALAAAAB21hZXN0cm8AAAAAAAAAAP//////////AAAAAAAAAIIAAAAVcGVybWl0LVgxMS1mb3J3YXJkaW5nAAAAAAAAABdwZXJtaXQtYWdlbnQtZm9yd2FyZGluZwAAAAAAAAAWcGVybWl0LXBvcnQtZm9yd2FyZGluZwAAAAAAAAAKcGVybWl0LXB0eQAAAAAAAAAOcGVybWl0LXVzZXItcmMAAAAAAAAAAAAAADMAAAALc3NoLWVkMjU1MTkAAAAgQnR05RmAcz04DZpbBI0hb6qqOtK/4wqneLswWWdv/wgAAABTAAAAC3NzaC1lZDI1NTE5AAAAQEHZFxROVtcdsQrpzLTgeA82TQYVyfg+5MTNaQuUG32SR2Yq5rMgO6JfTAxAeAUiRlnQ5XTdh6qC8DmZCiuUZgE="
	testScreeningCAKey  = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPhqkJNSTsK5057OO8rtgF+/bZIF8n2eEJncq0m7mMdY maestro-screening-ca"
)

func screeningImage() ScreeningImageConfig {
	return ScreeningImageConfig{
		ImageURL:    "https://images.example.com/screening.img",
		ImageSha:    testScreeningImageSha,
		RootFsLabel: "cloudimg-rootfs",
	}
}

// screeningConfig is validConfig with a screening image and, since the
// reconciler registers the image against a site, a site on every hall.
func screeningConfig() ModuleConfig {
	cfg := validConfig()
	cfg.ScreeningImage = screeningImage()
	for i := range cfg.DataHalls {
		cfg.DataHalls[i].SiteID = testScreeningSiteID
	}
	return cfg
}

func TestParseScreeningImageDigest(t *testing.T) {
	sha512 := strings.Repeat("ab", 64)
	for name, tc := range map[string]struct {
		sha     string
		want    string
		wantErr string
	}{
		"bare sha256":           {sha: testScreeningDigest, want: testScreeningDigest},
		"prefixed sha256":       {sha: testScreeningImageSha, want: testScreeningDigest},
		"uppercase normalized":  {sha: "SHA256:" + strings.ToUpper(testScreeningDigest), want: testScreeningDigest},
		"surrounding space":     {sha: "  " + testScreeningDigest + " ", want: testScreeningDigest},
		"bare sha512":           {sha: sha512, want: sha512},
		"prefixed sha512":       {sha: "sha512:" + sha512, want: sha512},
		"truncated":             {sha: "3fa85f64", wantErr: "want a full sha256 or sha512"},
		"prefixed wrong length": {sha: "sha256:3fa85f64", wantErr: "sha256 needs 64"},
		"unknown algorithm":     {sha: "md5:" + testScreeningDigest, wantErr: "unsupported algorithm"},
		"not hex":               {sha: strings.Repeat("zz", 32), wantErr: "not hexadecimal"},
		"empty":                 {sha: "", wantErr: "want a full"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := parseScreeningImageDigest(tc.sha)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("parseScreeningImageDigest(%q) error = %v, want containing %q", tc.sha, err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("parseScreeningImageDigest(%q) = (%q, %v), want %q", tc.sha, got, err, tc.want)
			}
		})
	}
}

func TestScreeningOSNameCarriesImageDigest(t *testing.T) {
	// Keep the literal: a change here renames every existing object, and the
	// ensure workflow would then create duplicates instead of reusing them.
	const want = "maestro-screening-3fa85f64"
	img := screeningImage()
	got, err := img.osName()
	if err != nil {
		t.Fatalf("osName returned error: %v", err)
	}
	if got != want {
		t.Fatalf("osName = %q, want %q", got, want)
	}
	if prefix := img.osNamePrefix(); prefix != "maestro-screening-" {
		t.Fatalf("osNamePrefix = %q", prefix)
	}

	bumped := img
	bumped.ImageSha = "sha256:" + strings.Repeat("0", 64)
	other, err := bumped.osName()
	if err != nil {
		t.Fatalf("osName returned error: %v", err)
	}
	if other == got || !img.isOSName(other) {
		t.Fatalf("a new image must yield a new name in the same family, got %q and %q", got, other)
	}

	custom := img
	custom.OSName = "screening"
	if got, _ := custom.osName(); got != "screening-3fa85f64" {
		t.Fatalf("custom base name not applied, got %q", got)
	}
	if _, err := (ScreeningImageConfig{}).osName(); err == nil {
		t.Fatal("osName without an image sha must fail")
	}
}

func TestScreeningImageDefaults(t *testing.T) {
	var empty ScreeningImageConfig
	if got := empty.baseName(); got != defaultScreeningOSName {
		t.Fatalf("baseName() = %q, want %q", got, defaultScreeningOSName)
	}
	if got := empty.rootFsLabel(); got != "cloudimg-rootfs" {
		t.Fatalf("rootFsLabel() = %q, want the Ubuntu cloud image label", got)
	}
	if got := empty.syncTimeout(); got != 30*time.Minute {
		t.Fatalf("syncTimeout() = %s, want 30m", got)
	}
	if got := empty.pollInterval(); got != 30*time.Second {
		t.Fatalf("pollInterval() = %s, want 30s", got)
	}
	custom := ScreeningImageConfig{OSName: "custom", RootFsLabel: "rootfs", SyncTimeout: 2 * time.Hour, PollInterval: 5 * time.Minute}
	if got := custom.baseName(); got != "custom" {
		t.Fatalf("baseName() = %q, want custom", got)
	}
	if got := custom.rootFsLabel(); got != "rootfs" {
		t.Fatalf("rootFsLabel() = %q, want rootfs", got)
	}
	if got := custom.syncTimeout(); got != 2*time.Hour {
		t.Fatalf("syncTimeout() = %s, want 2h", got)
	}
	if got := custom.pollInterval(); got != 5*time.Minute {
		t.Fatalf("pollInterval() = %s, want 5m", got)
	}
	if got := empty.reconcileInterval(); got != time.Hour {
		t.Fatalf("reconcileInterval() = %s, want 1h", got)
	}
}

func TestIsScreeningOSName(t *testing.T) {
	img := screeningImage()
	for name, tc := range map[string]struct {
		candidate string
		want      bool
	}{
		"exact family member": {"maestro-screening-3fa85f64", true},
		"other image":         {"maestro-screening-00000000", true},
		"uppercase digest":    {"maestro-screening-3FA85F64", true},
		"base name extended":  {"maestro-screening-extra-3fa85f64", false},
		"short digest":        {"maestro-screening-3fa8", false},
		"long digest":         {"maestro-screening-3fa85f64b1", false},
		"non hex digest":      {"maestro-screening-zzzzzzzz", false},
		"different base name": {"screening-3fa85f64", false},
		"prefix only":         {"maestro-screening-", false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := img.isOSName(tc.candidate); got != tc.want {
				t.Fatalf("isOSName(%q) = %t, want %t", tc.candidate, got, tc.want)
			}
		})
	}
}

func TestValidateScreening(t *testing.T) {
	withAuth := screeningConfig()
	withAuth.ScreeningImage.ImageAuthType = "bearer"
	withAuth.ScreeningImage.ImageAuthTokenPath = "/run/secrets/image-token"

	for name, tc := range map[string]struct {
		mutate  func(c *ModuleConfig)
		wantErr string
	}{
		"disabled":              {mutate: func(c *ModuleConfig) { *c = validConfig() }},
		"full":                  {mutate: func(c *ModuleConfig) {}},
		"with auth":             {mutate: func(c *ModuleConfig) { *c = withAuth }},
		"custom name":           {mutate: func(c *ModuleConfig) { c.ScreeningImage.OSName = "screening" }},
		"stray label when off":  {mutate: func(c *ModuleConfig) { *c = validConfig(); c.ScreeningImage.RootFsLabel = "x" }, wantErr: "image_url and image_sha are required"},
		"stray name when off":   {mutate: func(c *ModuleConfig) { *c = validConfig(); c.ScreeningImage.OSName = "x" }, wantErr: "image_url and image_sha are required"},
		"url without sha":       {mutate: func(c *ModuleConfig) { c.ScreeningImage.ImageSha = "" }, wantErr: "must be set together"},
		"sha without url":       {mutate: func(c *ModuleConfig) { c.ScreeningImage.ImageURL = "" }, wantErr: "must be set together"},
		"truncated sha":         {mutate: func(c *ModuleConfig) { c.ScreeningImage.ImageSha = "3fa85f64" }, wantErr: "image_sha"},
		"default root fs label": {mutate: func(c *ModuleConfig) { c.ScreeningImage.RootFsLabel = "" }},
		"name with space":       {mutate: func(c *ModuleConfig) { c.ScreeningImage.OSName = "bad name" }, wantErr: "must not contain spaces or slashes"},
		"auth type alone":       {mutate: func(c *ModuleConfig) { c.ScreeningImage.ImageAuthType = "bearer" }, wantErr: "must be set together"},
		"token path alone":      {mutate: func(c *ModuleConfig) { c.ScreeningImage.ImageAuthTokenPath = "/run/secrets/t" }, wantErr: "must be set together"},
		"unknown auth type":     {mutate: func(c *ModuleConfig) { *c = withAuth; c.ScreeningImage.ImageAuthType = "oauth" }, wantErr: "one of basic, bearer, token"},
		"custom timing": {mutate: func(c *ModuleConfig) {
			c.ScreeningImage.SyncTimeout = time.Hour
			c.ScreeningImage.PollInterval = time.Minute
		}},
		"stray timing when off":       {mutate: func(c *ModuleConfig) { *c = validConfig(); c.ScreeningImage.PollInterval = time.Minute }, wantErr: "image_url and image_sha are required"},
		"negative poll interval":      {mutate: func(c *ModuleConfig) { c.ScreeningImage.PollInterval = -time.Second }, wantErr: "poll_interval -1s must be positive"},
		"negative timeout":            {mutate: func(c *ModuleConfig) { c.ScreeningImage.SyncTimeout = -time.Minute }, wantErr: "must be positive"},
		"negative reconcile interval": {mutate: func(c *ModuleConfig) { c.ScreeningImage.ReconcileInterval = -time.Hour }, wantErr: "reconcile_interval -1h0m0s must be positive"},
		"poll slower than sync": {mutate: func(c *ModuleConfig) {
			c.ScreeningImage.SyncTimeout = time.Minute
			c.ScreeningImage.PollInterval = 2 * time.Minute
		}, wantErr: "must not exceed sync_timeout"},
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
		"digest error surfaces": {mutate: func(c *ModuleConfig) { c.ScreeningImage.ImageSha = "3fa85f64" }, wantErr: "image_sha"},
		"hall without site":     {mutate: func(c *ModuleConfig) { c.DataHalls[0].SiteID = "" }, wantErr: "data_halls[0].site_id is required when screening_image is configured"},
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

func TestRenderScreeningUserData(t *testing.T) {
	doc, err := renderScreeningUserData("  " + testScreeningCAKey + "\n")
	if err != nil {
		t.Fatalf("renderScreeningUserData returned error: %v", err)
	}
	if !strings.HasPrefix(doc, "#cloud-config\n") {
		t.Fatalf("user data must start with the cloud-config header, got %q", doc[:min(len(doc), 40)])
	}
	for _, want := range []string{
		"- name: maestro",
		"sudo: ALL=(ALL) NOPASSWD:ALL",
		"path: /etc/ssh/ca.pub",
		"      " + testScreeningCAKeyCanonical() + "\n",
		"path: /etc/ssh/sshd_config.d/50-maestro-screening-ca.conf",
		"TrustedUserCAKeys /etc/ssh/ca.pub",
		"screening image contract violated, sshd_config lacks Include",
		"systemctl try-reload-or-restart ssh",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("user data missing %q:\n%s", want, doc)
		}
	}
	if strings.Contains(doc, "- default") {
		t.Fatal("user data must not create the image's default user")
	}
	if strings.Contains(doc, ">> /etc/ssh/sshd_config") {
		t.Fatal("user data must not patch sshd_config; an image without the Include directive has to fail visibly")
	}
	if len(doc) > maxScreeningUserDataBytes {
		t.Fatalf("user data is %d bytes, over the NICo limit", len(doc))
	}
}

// TestRenderScreeningUserDataIsValidCloudConfig parses the document the way
// cloud-init will. A shell command with a colon inside an unquoted scalar
// reads as a YAML mapping and silently drops the runcmd, which is exactly the
// kind of mistake string assertions cannot see.
func TestRenderScreeningUserDataIsValidCloudConfig(t *testing.T) {
	doc, err := renderScreeningUserData(testScreeningCAKey)
	if err != nil {
		t.Fatalf("renderScreeningUserData returned error: %v", err)
	}
	var parsed struct {
		Users      []map[string]any `yaml:"users"`
		WriteFiles []struct {
			Path        string `yaml:"path"`
			Permissions string `yaml:"permissions"`
			Content     string `yaml:"content"`
		} `yaml:"write_files"`
		RunCmd []string `yaml:"runcmd"`
	}
	decoder := yaml.NewDecoder(strings.NewReader(doc))
	decoder.KnownFields(true)
	if err := decoder.Decode(&parsed); err != nil {
		t.Fatalf("rendered user data is not valid cloud-config YAML: %v\n%s", err, doc)
	}
	if len(parsed.Users) != 1 || parsed.Users[0]["name"] != "maestro" {
		t.Fatalf("users = %v, want exactly the maestro user", parsed.Users)
	}
	if len(parsed.WriteFiles) != 2 || strings.TrimSpace(parsed.WriteFiles[0].Content) != testScreeningCAKeyCanonical() {
		t.Fatalf("write_files = %+v, want the CA key and the drop-in", parsed.WriteFiles)
	}
	if len(parsed.RunCmd) != 2 || !strings.HasPrefix(parsed.RunCmd[0], "grep -q") || parsed.RunCmd[1] != "systemctl try-reload-or-restart ssh" {
		t.Fatalf("runcmd = %q, want the Include assertion then the reload as two string entries", parsed.RunCmd)
	}
	// The grep pattern must reach the shell with single backslashes, which the
	// double-quoted YAML scalar has to spell as doubled ones in the template.
	if !strings.Contains(parsed.RunCmd[0], `sshd_config.d/\*\.conf'`) || strings.Contains(parsed.RunCmd[0], `\\`) {
		t.Fatalf("grep pattern escaping wrong after YAML decoding: %q", parsed.RunCmd[0])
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
