// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurm

import (
	"encoding/json"
	"testing"
	"time"

	"go.temporal.io/sdk/workflow"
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
		"sync_enabled": true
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

	// A config that round-trips its snake_case fields must pass Validate.
	if err := c.Validate(); err != nil {
		t.Errorf("Validate after round-trip: %v", err)
	}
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
