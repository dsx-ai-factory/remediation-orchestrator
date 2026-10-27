// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Tests for the neutral per-cluster configuration
package touchless

import (
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

// a platform is selectable only through its registry entry, so a name with
// no parser or assembly behind it fails at config load
func TestModuleConfigValidate(t *testing.T) {
	if err := (ModuleConfig{Platform: PlatformSlurm}).Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	for _, platform := range []string{"k8s", ""} {
		err := (ModuleConfig{Platform: platform}).Validate()
		if err == nil || !strings.Contains(err.Error(), "not supported") {
			t.Errorf("platform %q: Validate() = %v, want it refused as unregistered", platform, err)
		}
		if _, err := NewPipeline(ModuleConfig{Platform: platform}, nil, PlatformDeps{}); err == nil {
			t.Errorf("platform %q: NewPipeline assembled a platform with no registry entry", platform)
		}
	}
}

// a spec authoring another platform's block on a Slurm-wired cluster is
// refused at load, never carried unread
func TestParseBindingsRefusesForeignPlatformBlock(t *testing.T) {
	raw := rootDict()
	raw["bindings"].(map[string]any)["k8s"] = map[string]any{}
	if _, err := parseTestSpec(raw); err == nil || !strings.Contains(err.Error(), "k8s") {
		t.Errorf("parseTestSpec() error = %v, want the foreign block refused", err)
	}
}

// the registry's Slurm assembly refuses a platform module of any other type
func TestNewPipelineRefusesWrongPlatformModule(t *testing.T) {
	_, err := NewPipeline(ModuleConfig{Platform: PlatformSlurm}, New(Deps{}), PlatformDeps{})
	if err == nil || !strings.Contains(err.Error(), "*slurm.Module") {
		t.Errorf("NewPipeline() error = %v, want the wrong module type refused", err)
	}
}

// pins the toml surface the module loader decodes: a renamed tag silently
// orphans every deployed config
func TestModuleConfigTOMLDecode(t *testing.T) {
	var cfg ModuleConfig
	_, err := toml.Decode(`
platform = "slurm"
bcm_module = "bcm_primary"
`, &cfg)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("decoded config rejected: %v", err)
	}
	if cfg.Platform != PlatformSlurm || cfg.BCMModule != "bcm_primary" {
		t.Errorf("decoded config = %+v, want every field populated from its tag", cfg)
	}
}
