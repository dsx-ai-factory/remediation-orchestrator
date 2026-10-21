// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package dpulivetest

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Config keeps disruptive targets and approved site contracts explicit, so
// discovering a deployment never silently authorizes a hardware operation.
type Config struct {
	Fixture            FixtureConfig `toml:"fixture" json:"-"`
	ApprovalReference  string        `toml:"approval_reference" json:"approval_reference"`
	ApprovedUntil      time.Time     `toml:"approved_until" json:"approved_until"`
	DeploymentRevision string        `toml:"deployment_revision" json:"deployment_revision"`
	TemporalAddress    string        `toml:"temporal_address" json:"temporal_address"`
	TemporalNamespace  string        `toml:"temporal_namespace" json:"temporal_namespace"`
	WorkflowMode       string        `toml:"workflow_mode" json:"workflow_mode"`
	TemporalTLS        TLS           `toml:"temporal_tls" json:"temporal_tls"`
	DatabaseEnv        string        `toml:"database_env" json:"database_env"`
	MQTTBroker         string        `toml:"mqtt_broker" json:"mqtt_broker"`
	MQTTTLS            TLS           `toml:"mqtt_tls" json:"mqtt_tls"`
	MQTTUsernameEnv    string        `toml:"mqtt_username_env" json:"mqtt_username_env"`
	MQTTPasswordEnv    string        `toml:"mqtt_password_env" json:"mqtt_password_env"`
	Adapter            []string      `toml:"adapter" json:"adapter"`
	Timeout            string        `toml:"timeout" json:"timeout"`
	PollInterval       string        `toml:"poll_interval" json:"poll_interval"`
	Cases              []Case        `toml:"cases" json:"cases"`
}

// TLS permits mTLS and private trust roots without putting credential contents
// into a test manifest or an evidence report.
type TLS struct {
	CA          string `toml:"ca" json:"ca"`
	Certificate string `toml:"certificate" json:"certificate"`
	Key         string `toml:"key" json:"key"`
	ServerName  string `toml:"server_name" json:"server_name"`
}

// Case binds one scenario to the exact owner-approved target and deployed
// callback. Targets may be reused only after operator recovery and cooldown.
type Case struct {
	Action            string            `toml:"action" json:"action"`
	Scenario          string            `toml:"scenario" json:"scenario"`
	DataHall          string            `toml:"data_hall" json:"data_hall"`
	SiteID            string            `toml:"site_id" json:"site_id"`
	HostID            string            `toml:"host_id" json:"host_id"`
	DpuIDs            []string          `toml:"dpu_ids" json:"dpu_ids"`
	TenantUUID        string            `toml:"tenant_uuid" json:"tenant_uuid"`
	TenantID          string            `toml:"tenant_id" json:"tenant_id"`
	Script            string            `toml:"script" json:"script"`
	Entrypoint        string            `toml:"entrypoint" json:"entrypoint"`
	NICoModule        string            `toml:"nico_module" json:"nico_module"`
	ContractReference string            `toml:"contract_reference" json:"contract_reference"`
	ReadyStates       []string          `toml:"ready_states" json:"ready_states"`
	HostReadyStates   []string          `toml:"host_ready_states" json:"host_ready_states"`
	DownStates        []string          `toml:"down_states" json:"down_states"`
	HealthSource      string            `toml:"health_source" json:"health_source"`
	RequiredProbes    []string          `toml:"required_probes" json:"required_probes"`
	StableFor         string            `toml:"stable_for" json:"stable_for"`
	MaxHealthAge      string            `toml:"max_health_age" json:"max_health_age"`
	ExpectedVersions  map[string]string `toml:"expected_versions" json:"expected_versions"`
}

var scenarios = []string{"recovery", "duplicates", "stale", "assigned", "disabled", "nico_failure", "ambiguous", "unsuccessful_recovery", "worker_failover", "mqtt_reconnect", "deployment_restart"}

// ID keeps evidence filenames and case selection stable across deployments.
func (c Case) ID() string { return c.Action + "/" + c.Scenario }

func (c Case) disruptive() bool {
	return !slices.Contains([]string{"stale", "assigned", "disabled"}, c.Scenario)
}

func (c Case) resilient() bool {
	return slices.Contains([]string{"worker_failover", "mqtt_reconnect", "deployment_restart"}, c.Scenario)
}

func (c Case) success() bool {
	return slices.Contains([]string{"recovery", "duplicates", "worker_failover", "mqtt_reconnect", "deployment_restart"}, c.Scenario)
}

// Validate rejects incomplete matrices before connecting or invoking a site
// adapter; a filtered run still starts from an explicit full acceptance plan.
func (c Config) Validate(now time.Time) error {
	for _, value := range []string{c.ApprovalReference, c.DeploymentRevision, c.TemporalAddress, c.TemporalNamespace, c.DatabaseEnv, c.MQTTBroker} {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("approval, revision, connection settings and credential environment names are required")
		}
	}
	if !c.ApprovedUntil.After(now) || len(c.Adapter) == 0 || c.Adapter[0] == "" {
		return fmt.Errorf("unexpired owner approval and an explicit site adapter are required")
	}
	timeout, err := time.ParseDuration(c.Timeout)
	if err != nil || timeout <= 0 || timeout > 24*time.Hour {
		return fmt.Errorf("timeout must be positive and at most 24h")
	}
	poll, err := time.ParseDuration(c.PollInterval)
	if err != nil || poll < time.Second || poll >= timeout {
		return fmt.Errorf("poll_interval must be >=1s and shorter than timeout")
	}
	if c.WorkflowMode != "single" && c.WorkflowMode != "multi" {
		return fmt.Errorf("workflow_mode must be single or multi")
	}
	seen := map[string]bool{}
	for _, tc := range c.Cases {
		if (tc.Action != "restart" && tc.Action != "firmware") || (!slices.Contains(scenarios, tc.Scenario) && (tc.Action != "firmware" || tc.Scenario != "wrong_version")) {
			return fmt.Errorf("unsupported case %q", tc.ID())
		}
		if seen[tc.ID()] {
			return fmt.Errorf("duplicate case %q", tc.ID())
		}
		seen[tc.ID()] = true
		for _, value := range []string{tc.DataHall, tc.HostID, tc.Script, tc.Entrypoint, tc.NICoModule, tc.ContractReference, tc.TenantID, tc.HealthSource} {
			if value == "" || value != strings.TrimSpace(value) {
				return fmt.Errorf("%s: target, callback, NICo module and contract must be explicit", tc.ID())
			}
		}
		if _, err := uuid.Parse(tc.SiteID); err != nil {
			return fmt.Errorf("%s: invalid site UUID", tc.ID())
		}
		if _, err := uuid.Parse(tc.TenantUUID); err != nil {
			return fmt.Errorf("%s: invalid tenant UUID", tc.ID())
		}
		stable, err := time.ParseDuration(tc.StableFor)
		if err != nil || stable < poll || stable >= timeout {
			return fmt.Errorf("%s: invalid stable_for", tc.ID())
		}
		age, err := time.ParseDuration(tc.MaxHealthAge)
		if err != nil || age < poll || age > timeout {
			return fmt.Errorf("%s: invalid max_health_age", tc.ID())
		}
		if len(tc.RequiredProbes) == 0 || (tc.Action == "restart" && len(tc.DownStates) == 0) {
			return fmt.Errorf("%s: probes and restart down states must be explicit", tc.ID())
		}
		if len(tc.DpuIDs) == 0 || (tc.Action == "restart" && len(tc.DpuIDs) != 1) || len(tc.ReadyStates) == 0 || len(tc.HostReadyStates) == 0 {
			return fmt.Errorf("%s: DPU scope and ready states are required", tc.ID())
		}
		ids := map[string]bool{}
		for _, id := range tc.DpuIDs {
			if id == "" || id == tc.HostID || ids[id] {
				return fmt.Errorf("%s: invalid DPU scope", tc.ID())
			}
			ids[id] = true
		}
		if tc.Action == "firmware" && len(tc.ExpectedVersions) == 0 {
			return fmt.Errorf("%s: approved firmware versions are required", tc.ID())
		}
		for component, version := range tc.ExpectedVersions {
			if component == "" || version == "" {
				return fmt.Errorf("%s: empty firmware component/version", tc.ID())
			}
		}
	}
	for _, action := range []string{"restart", "firmware"} {
		for _, scenario := range scenarios {
			if !seen[action+"/"+scenario] {
				return fmt.Errorf("missing required case %s/%s", action, scenario)
			}
		}
	}
	if !seen["firmware/wrong_version"] {
		return fmt.Errorf("missing required case firmware/wrong_version")
	}
	return nil
}
