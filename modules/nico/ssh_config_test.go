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

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/vaultssh"
)

func validSSHConfig() SSHConfig {
	return SSHConfig{VaultConfig: vaultssh.Config{
		Addr:          "https://vault.example",
		AuthMountPath: "jwt/k8s/cluster",
		AuthRole:      "maestro-screening-ssh-issuer",
		Mount:         "ssh/maestro-screening",
		SSHRole:       "maestro",
	}}
}

func TestSSHConfigDefaults(t *testing.T) {
	// One Vault serves every deployment, so only addr and auth_mount_path
	// vary and TOML must be able to omit the rest. These values are the
	// contract in docs/nico-ssh-vault-setup.md.
	minimal := SSHConfig{VaultConfig: vaultssh.Config{
		Addr:          "https://vault.example",
		AuthMountPath: "jwt/k8s/cluster",
	}}
	if err := minimal.validate(); err != nil {
		t.Fatalf("minimal config rejected: %v", err)
	}
	got := minimal.vaultConfig()
	want := vaultssh.Config{
		Addr:                    "https://vault.example",
		AuthMountPath:           "jwt/k8s/cluster",
		AuthRole:                "maestro-screening-ssh-issuer",
		ServiceAccountTokenPath: "/var/run/secrets/vault/token",
		Mount:                   "ssh/maestro-screening",
		SSHRole:                 "maestro",
	}
	if got != want {
		t.Errorf("vaultConfig() = %+v, want %+v", got, want)
	}

	// An explicit value must win over its default.
	custom := minimal
	custom.VaultConfig.Mount = "ssh/other"
	if got := custom.vaultConfig().Mount; got != "ssh/other" {
		t.Errorf("mount = %q, want the configured value to override the default", got)
	}
}

func TestSSHConfigExecutionDefaults(t *testing.T) {
	// The execution settings must all be omittable: a [modules.nico.ssh]
	// block with only the two Vault lines is the documented minimum.
	minimal := SSHConfig{}
	if got := minimal.username(); got != "maestro" {
		t.Errorf("username() = %q, want maestro", got)
	}
	if got := minimal.executionManagementDirectory(); got != "/tmp/maestro-nico-ssh" {
		t.Errorf("executionManagementDirectory() = %q, want /tmp/maestro-nico-ssh", got)
	}
	if got := minimal.connectTimeout(); got != 30*time.Second {
		t.Errorf("connectTimeout() = %s, want 30s", got)
	}
	if got := minimal.commandRetryWait(); got != 30*time.Second {
		t.Errorf("commandRetryWait() = %s, want 30s", got)
	}
	custom := SSHConfig{
		Username:                     "operator",
		ExecutionManagementDirectory: "/var/lib/nico-ssh",
		ConnectTimeout:               5 * time.Second,
		CommandRetryWait:             time.Millisecond,
	}
	if custom.username() != "operator" ||
		custom.executionManagementDirectory() != "/var/lib/nico-ssh" ||
		custom.connectTimeout() != 5*time.Second ||
		custom.commandRetryWait() != time.Millisecond {
		t.Error("explicit values must win over their defaults")
	}
}

func TestSSHConfigValidate(t *testing.T) {
	valid := validSSHConfig()
	if err := valid.validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}

	// A bad vault must fail at boot, and the error must say which section
	// to fix.
	invalid := validSSHConfig()
	invalid.VaultConfig.Addr = ""
	err := invalid.validate()
	if err == nil || !strings.Contains(err.Error(), "ssh.vault_config") {
		t.Errorf("error = %v, want one naming ssh.vault_config", err)
	}

	// Vault's valid_principals is comma-separated, so a comma would silently
	// request a certificate for a second principal. Caught at boot, not at
	// the first dial.
	badUsername := validSSHConfig()
	badUsername.Username = "maestro,root"
	if err := badUsername.validate(); err == nil || !strings.Contains(err.Error(), "ssh.username") {
		t.Errorf("error = %v, want one naming ssh.username", err)
	}

	// Validation reads the post-default values, so only an explicit negative
	// can fail — an omitted field falls back to its default.
	negativeTimeout := validSSHConfig()
	negativeTimeout.ConnectTimeout = -time.Second
	if err := negativeTimeout.validate(); err == nil || !strings.Contains(err.Error(), "ssh.connect_timeout") {
		t.Errorf("error = %v, want one naming ssh.connect_timeout", err)
	}
	negativeWait := validSSHConfig()
	negativeWait.CommandRetryWait = -time.Second
	if err := negativeWait.validate(); err == nil || !strings.Contains(err.Error(), "ssh.command_retry_wait") {
		t.Errorf("error = %v, want one naming ssh.command_retry_wait", err)
	}

	// The directory lands in the remote launch script unquoted, so a relative
	// path or shell metacharacters must fail at boot, not on the node.
	for _, directory := range []string{"relative/path", `/tmp/$(whoami)`, "/tmp/with space", `/tmp/tick"`} {
		badDirectory := validSSHConfig()
		badDirectory.ExecutionManagementDirectory = directory
		if err := badDirectory.validate(); err == nil || !strings.Contains(err.Error(), "ssh.execution_management_directory") {
			t.Errorf("directory %q: error = %v, want one naming ssh.execution_management_directory", directory, err)
		}
	}
	goodDirectory := validSSHConfig()
	goodDirectory.ExecutionManagementDirectory = "/var/lib/maestro-nico_ssh.d"
	if err := goodDirectory.validate(); err != nil {
		t.Errorf("a plain absolute directory was rejected: %v", err)
	}
}

func TestModuleConfigValidatesSSH(t *testing.T) {
	// The module config must reach SSHConfig.validate, or a bad Vault setup
	// would only surface on the first activity.
	cfg := ModuleConfig{
		DisableNICoREST: true,
		DataHalls:       []DataHallConfig{{Cluster: "dh1", AdminGRPCAddr: "localhost:1"}},
		SSH:             &SSHConfig{VaultConfig: vaultssh.Config{Addr: "http://vault.example"}},
	}
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "ssh.vault_config") {
		t.Errorf("error = %v, want the nested ssh.vault_config failure", err)
	}

	// Leaving the section out disables the feature rather than failing boot
	// as long as no screening image is configured, which validConfig has
	// none of: validation must not reject or even mention the absent section.
	cfg.SSH = nil
	if err := cfg.Validate(); err != nil && strings.Contains(err.Error(), "ssh") {
		t.Errorf("config without ssh should not fail on ssh, got %v", err)
	}
}
