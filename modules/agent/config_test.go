// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"strings"
	"testing"
	"time"
)

func TestModuleConfig_WithDefaultsLeavesModelUnset(t *testing.T) {
	cfg := (ModuleConfig{}).WithDefaults()

	if cfg.DefaultCapability != "standard" {
		t.Errorf("DefaultCapability = %q, want standard", cfg.DefaultCapability)
	}
	if cfg.DefaultModel != "" {
		t.Errorf("DefaultModel = %q, want no implicit model", cfg.DefaultModel)
	}
}

// policyFirstSet is a policy_first that the configuration names.
func policyFirstSet(on bool) *bool { return &on }

// An unset policy_first follows require_approval: a deployment that asks a
// person about marked calls offers the choices of an approval with no second
// switch, and a deployment that leaves approval off makes no policy call. A
// policy_first that the configuration names holds either way.
func TestModuleConfig_WithDefaultsPolicyFirstFollowsRequireApproval(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  ModuleConfig
		want bool
	}{
		{name: "nothing set", cfg: ModuleConfig{}},
		{name: "require_approval on", cfg: ModuleConfig{RequireApproval: true}, want: true},
		{name: "require_approval on, policy_first off", cfg: ModuleConfig{RequireApproval: true, PolicyFirst: policyFirstSet(false)}},
		{name: "require_approval off, policy_first on", cfg: ModuleConfig{PolicyFirst: policyFirstSet(true)}, want: true},
		{name: "require_approval off, policy_first off", cfg: ModuleConfig{PolicyFirst: policyFirstSet(false)}},
	} {
		cfg := tc.cfg.WithDefaults()
		if got := cfg.policyFirst(); got != tc.want {
			t.Errorf("%s: policyFirst() = %v, want %v", tc.name, got, tc.want)
		}
		settings := approvalPolicySettings{PolicyFirst: cfg.policyFirst()}
		if got := settings.policyOn(); got != tc.want {
			t.Errorf("%s: policyOn() = %v, want %v", tc.name, got, tc.want)
		}
	}
	// A configuration that did not pass through WithDefaults reads an unset
	// switch as off.
	if (ModuleConfig{RequireApproval: true}).policyFirst() {
		t.Error("an unset policy_first read as on before WithDefaults")
	}
}

// A policy timeout longer than one attempt of the policy activity could not
// take effect and is rejected at start. The rules compiled into the binary
// allow an approval that has no expiry, so a policy needs no approval_timeout.
func TestModuleConfig_ValidateRejectsPolicySettingsThatCannotWork(t *testing.T) {
	const dataFile = "/etc/config/agent-policy/data.json"
	for _, tc := range []struct {
		name    string
		cfg     ModuleConfig
		wantErr string
	}{
		{name: "no policy settings", cfg: ModuleConfig{}},
		{name: "policy timeout at the limit", cfg: ModuleConfig{PolicyTimeout: policyActivityStartToClose}},
		{name: "policy timeout above the limit", cfg: ModuleConfig{PolicyTimeout: policyActivityStartToClose + time.Second}, wantErr: "policy_timeout"},
		{name: "embedded rules with an approval timeout", cfg: ModuleConfig{PolicyDataFile: dataFile, ApprovalTimeout: 30 * time.Minute}},
		{name: "embedded rules without an approval timeout", cfg: ModuleConfig{PolicyDataFile: dataFile}},
		{name: "policy first with no file and no approval timeout", cfg: ModuleConfig{PolicyFirst: policyFirstSet(true)}},
		{name: "own rules directory without an approval timeout", cfg: ModuleConfig{PolicyDataFile: dataFile, PolicyRulesDir: "/etc/config/agent-policy/rules"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.WithDefaults().Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want no error", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Validate() = %v, want an error that names %s", err, tc.wantErr)
			}
		})
	}
}

// The policy is consulted when any policy setting is present. The data
// document is optional, so policy_first alone, or a rules directory alone,
// turns the policy on; with none of the three a run makes no policy call.
func TestApprovalPolicySettings_PolicyOn(t *testing.T) {
	for _, tc := range []struct {
		name     string
		settings approvalPolicySettings
		want     bool
	}{
		{name: "no policy settings", settings: approvalPolicySettings{ApprovalTimeout: time.Minute, PolicyTimeout: time.Second, ApprovalNotify: "C123"}},
		{name: "a query alone names no policy", settings: approvalPolicySettings{PolicyQuery: "data.example.decision"}},
		{name: "policy first alone", settings: approvalPolicySettings{PolicyFirst: true}, want: true},
		{name: "a data file alone", settings: approvalPolicySettings{PolicyDataFile: "/etc/config/agent-policy/data.json"}, want: true},
		{name: "a rules directory alone", settings: approvalPolicySettings{PolicyRulesDir: "/etc/config/agent-policy/rules"}, want: true},
	} {
		if got := tc.settings.policyOn(); got != tc.want {
			t.Errorf("%s: policyOn() = %v, want %v", tc.name, got, tc.want)
		}
	}
}
