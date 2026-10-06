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

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/vaultssh"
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

	// Leaving the section out disables the feature rather than failing boot:
	// validation must not reject (or even mention) the absent section.
	cfg.SSH = nil
	if err := cfg.Validate(); err != nil && strings.Contains(err.Error(), "ssh") {
		t.Errorf("config without ssh should not fail on ssh, got %v", err)
	}
}
