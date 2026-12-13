// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurm

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

// TestModuleConfigJSONRoundTrip guards the onboarding /config/step path, which
// decodes each module's TOML into a map, re-marshals it to JSON, and unmarshals
// that JSON into the module's config struct. Without json tags matching the
// snake_case TOML keys, Go's case-insensitive field matching cannot map
// "sync_interval" to SyncInterval, so every snake_case field is silently
// dropped and the persisted slurm config comes back empty (failing Validate on
// an empty sync_interval).
func TestModuleConfigJSONRoundTrip(t *testing.T) {
	raw := []byte(`{
		"sync_interval": "6m",
		"cluster_id": "cluster01",
		"breakfix_batch_size": 10,
		"scontrol_node_tag": "scontrol-host",
		"sync_enabled": true,
		"breakfix_policies": {
			"breakfix_reservation": "oos_triage_breakfix",
			"allowed_ingest_reservations": ["res_1", "res_2"]
		}
	}`)

	var c ModuleConfig
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if c.SyncInterval != "6m" {
		t.Errorf("SyncInterval = %q, want 6m", c.SyncInterval)
	}
	if c.ClusterID != "cluster01" {
		t.Errorf("ClusterID = %q, want cluster01", c.ClusterID)
	}
	if c.BreakfixBatchSize != 10 {
		t.Errorf("BreakfixBatchSize = %d, want 10", c.BreakfixBatchSize)
	}
	if c.ScontrolNodeTag != "scontrol-host" {
		t.Errorf("ScontrolNodeTag = %q, want scontrol-host", c.ScontrolNodeTag)
	}
	if !c.SyncEnabled {
		t.Error("SyncEnabled = false, want true")
	}
	if got := c.BreakfixPolicies.AllowedIngestReservations; len(got) != 2 || got[0] != "res_1" || got[1] != "res_2" {
		t.Errorf("AllowedIngestReservations = %v, want [res_1 res_2]", got)
	}
	if got := c.BreakfixPolicies.BreakfixReservation; got != "oos_triage_breakfix" {
		t.Errorf("BreakfixReservation = %q, want oos_triage_breakfix", got)
	}

	// A config that round-trips its snake_case fields must pass Validate.
	if err := c.Validate(); err != nil {
		t.Errorf("Validate after round-trip: %v", err)
	}
}

func TestBreakfixPoliciesConfigFromParsedConfig(t *testing.T) {
	cfg, err := breakfixPoliciesConfigFromParsedConfig(&tenant.ParsedConfig{
		Modules: map[string]any{
			"slurm": map[string]any{
				"breakfix_policies": map[string]any{
					"breakfix_reservation":        "breakfix",
					"allowed_ingest_reservations": []any{"ingest-a", "ingest-b"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("breakfixPoliciesConfigFromParsedConfig() error = %v", err)
	}
	if cfg.BreakfixReservation != "breakfix" {
		t.Errorf("BreakfixReservation = %q, want breakfix", cfg.BreakfixReservation)
	}
	if got := cfg.AllowedIngestReservations; len(got) != 2 || got[0] != "ingest-a" || got[1] != "ingest-b" {
		t.Errorf("AllowedIngestReservations = %v, want [ingest-a ingest-b]", got)
	}

	_, err = breakfixPoliciesConfigFromParsedConfig(&tenant.ParsedConfig{
		Modules: map[string]any{
			"slurm": map[string]any{
				"breakfix_policies": map[string]any{
					"allowed_ingest_reservations": "not-a-list",
				},
			},
		},
	})
	if err == nil {
		t.Error("breakfixPoliciesConfigFromParsedConfig() error = nil, want typed decode error")
	}
}

func TestModuleConfigValidateBreakfixReservation(t *testing.T) {
	tests := []struct {
		name        string
		reservation string
		wantError   bool
	}{
		{name: "omitted"},
		{name: "valid", reservation: "oos_triage-breakfix.1"},
		{name: "invalid", reservation: "oos triage", wantError: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := ModuleConfig{
				ClusterID:         "cluster",
				SyncInterval:      "1m",
				BreakfixBatchSize: 1,
				ScontrolNodeTag:   "slurm",
				BreakfixPolicies: BreakfixPoliciesConfig{
					BreakfixReservation: test.reservation,
				},
			}
			err := config.Validate()
			if test.wantError && err == nil {
				t.Fatal("Validate() error = nil, want invalid breakfix reservation error")
			}
			if !test.wantError && err != nil {
				t.Fatalf("Validate() error = %v", err)
			}
		})
	}
}

func TestConfigDescriptorBreakfixReservation(t *testing.T) {
	desc, ok := modules.GetModuleConfigDescriptor("slurm")
	if !ok {
		t.Fatal("slurm module not registered with a ConfigDescriptor")
	}

	for _, group := range desc.FieldGroups {
		for _, row := range group.Rows {
			for _, field := range row.Fields {
				if field.JSONPath != "breakfix_policies.breakfix_reservation" {
					continue
				}
				if field.ID != "slurm-breakfix-reservation" {
					t.Errorf("breakfix reservation field ID = %q, want %q", field.ID, "slurm-breakfix-reservation")
				}
				if field.Type != "text" {
					t.Errorf("breakfix reservation field type = %q, want %q", field.Type, "text")
				}
				return
			}
		}
	}

	t.Error("ConfigDescriptor missing breakfix reservation field")
}

func TestPollingIntervalOverride(t *testing.T) {
	config := ModuleConfig{SyncInterval: "1s", ClusterID: "cluster", BreakfixBatchSize: 1, ScontrolNodeTag: "scontrol-host", PollingIntervalOverride: "200ms"}
	if err := config.Validate(); err != nil {
		t.Errorf("Validate() error = %v", err)
	}
	config.PollingIntervalOverride = "soon"
	if err := config.Validate(); err == nil {
		t.Error("Validate() with an unparsable polling_interval_override = nil, want error")
	}

	var options workflow.ActivityOptions
	pollingRetryPolicy("200ms")(&options)
	policy := options.RetryPolicy
	if policy.InitialInterval != 200*time.Millisecond || policy.MaximumInterval != 200*time.Millisecond || policy.BackoffCoefficient != 1 {
		t.Errorf("pollingRetryPolicy(200ms) = %+v, want a fixed 200ms interval", policy)
	}

	pollingRetryPolicy("")(&options)
	if options.RetryPolicy.InitialInterval != 5*time.Second {
		t.Errorf("pollingRetryPolicy(\"\") initial interval = %v, want the quick polling 5s", options.RetryPolicy.InitialInterval)
	}
}

func validSlurmTestConfig() ModuleConfig {
	return ModuleConfig{SyncInterval: "1s", ClusterID: "cluster", BreakfixBatchSize: 1, ScontrolNodeTag: "scontrol-host"}
}

func TestWorkloadSyncConfig(t *testing.T) {
	const key = "workload_sync_enabled"
	var fields []modules.FormField
	for _, group := range (ModuleConfig{}).ConfigDescriptor().FieldGroups {
		for _, row := range group.Rows {
			for _, field := range row.Fields {
				if field.JSONPath == key {
					fields = append(fields, field)
				}
			}
		}
	}
	if len(fields) != 1 || fields[0].Type != "checkbox" || fields[0].Required {
		t.Fatalf("expected one optional workload checkbox, got %+v", fields)
	}
	for _, prerequisite := range []string{"Sync Enabled", "positive Sync Interval", "nonblank Scontrol Node Tag", "skip_real_sync = false"} {
		if !strings.Contains(fields[0].HelpText, prerequisite) {
			t.Errorf("workload help omits %q: %s", prerequisite, fields[0].HelpText)
		}
	}
	cfg := validSlurmTestConfig()
	if cfg.WorkloadSyncEnabled || cfg.Validate() != nil {
		t.Fatal("workload sync must default to off")
	}
	cfg.SyncEnabled = true
	if _, err := toml.Decode(fields[0].JSONPath+" = true", &cfg); err != nil || !cfg.WorkloadSyncEnabled {
		t.Fatalf("TOML opt-in: %v", err)
	}
	data, err := json.Marshal(cfg)
	if err != nil || !strings.Contains(string(data), `"`+key+`":true`) {
		t.Fatalf("JSON opt-in: %s, %v", data, err)
	}
	var on ModuleConfig
	if err := json.Unmarshal(data, &on); err != nil || !on.WorkloadSyncEnabled || on.Validate() != nil {
		t.Fatalf("round trip: %v, %v", err, on.Validate())
	}
	for _, tc := range []struct {
		key    string
		change func(*ModuleConfig)
	}{
		{"sync_enabled", func(c *ModuleConfig) { c.SyncEnabled = false }},
		{"skip_real_sync", func(c *ModuleConfig) { c.SkipRealSync = true }},
		{"sync_interval", func(c *ModuleConfig) { c.SyncInterval = "0s" }},
		{"sync_interval", func(c *ModuleConfig) { c.SyncInterval = "-1m" }},
		{"scontrol_node_tag", func(c *ModuleConfig) { c.ScontrolNodeTag = "  " }},
		{"scontrol_node_tag", func(c *ModuleConfig) { c.ScontrolNodeTag = "" }},
	} {
		c := on
		tc.change(&c)
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), tc.key) {
			t.Errorf("%s: got %v", tc.key, err)
		}
		c.WorkloadSyncEnabled = false
		if err := c.Validate(); (err != nil) != (c.ScontrolNodeTag == "") {
			t.Errorf("opted out: unexpected validation for %s: %v", tc.key, err)
		}
	}
}

func TestTopologySourceValidate(t *testing.T) {
	t.Parallel()

	base := validSlurmTestConfig()
	rackNaming := RackNamingConfig{NodeIDPattern: `^(pool\d+-(\d+))$`, RackNameMatchGroup: 1, NodeIndexMatchGroup: 2, NodesPerRack: 1}

	tests := []struct {
		name    string
		source  string
		pattern RackNamingConfig
		wantErr bool
	}{
		{name: "empty defaults to slurm", source: ""},
		{name: "slurm", source: TopologySourceSlurm},
		{name: "rack_naming with pattern", source: TopologySourceRackNaming, pattern: rackNaming},
		{name: "rack_naming without pattern", source: TopologySourceRackNaming, wantErr: true},
		{name: "unknown value", source: "nautobot", wantErr: true},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := base
			cfg.TopologySource = tt.source
			cfg.RackNamingPattern = tt.pattern
			if err := cfg.Validate(); (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestConfigDescriptorTopologySource(t *testing.T) {
	t.Parallel()

	desc, ok := modules.GetModuleConfigDescriptor("slurm")
	if !ok {
		t.Fatal("slurm module not registered with a ConfigDescriptor")
	}
	var field *modules.FormField
	for _, group := range desc.FieldGroups {
		for _, row := range group.Rows {
			for i := range row.Fields {
				if row.Fields[i].JSONPath == "topology_source" {
					field = &row.Fields[i]
				}
			}
		}
	}
	if field == nil {
		t.Fatal("ConfigDescriptor missing topology_source field")
	}
	if field.Placeholder != TopologySourceSlurm {
		t.Errorf("topology_source placeholder = %q, want the runtime default %q", field.Placeholder, TopologySourceSlurm)
	}
	if field.Required {
		t.Error("topology_source must be optional; an empty value keeps the default")
	}

	// the form submits JSON keyed by JSONPath, so the payload must land on the config field
	var cfg ModuleConfig
	if err := json.Unmarshal([]byte(`{"`+field.JSONPath+`":"rack_naming"}`), &cfg); err != nil {
		t.Fatalf("unmarshal form payload: %v", err)
	}
	if cfg.TopologySource != TopologySourceRackNaming {
		t.Errorf("TopologySource = %q, want %q", cfg.TopologySource, TopologySourceRackNaming)
	}
	var empty ModuleConfig
	if err := json.Unmarshal([]byte(`{}`), &empty); err != nil {
		t.Fatalf("unmarshal empty payload: %v", err)
	}
	if empty.TopologySource != "" {
		t.Errorf("empty payload TopologySource = %q, want empty (resolved as %q)", empty.TopologySource, TopologySourceSlurm)
	}
}
