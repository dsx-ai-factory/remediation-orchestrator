// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package insights

import (
	"fmt"
	"regexp"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
)

type ModuleConfig struct {
	IntervalSecs      int      `toml:"interval_secs"`
	UnattendanceRules []string `toml:"unattendance_rules"`
	SkipNoWorkflow    bool     `toml:"skip_no_workflow"`
	// Remove ClusterID - we'll query all clusters

	// Ticket configuration for hyperlinks
	JiraIssueBaseURL     string   `toml:"jira_issue_base_url"`
	JiraIssueProjects    []string `toml:"jira_issue_projects"`
	ProviderIssueBaseURL string   `toml:"provider_issue_base_url"`
	ProviderIssuePrefix  string   `toml:"provider_issue_prefix"`

	// Allowed Slurm drain reason tags for break/fix automation
	// These tags indicate nodes that break/fix automation is allowed to pick up
	AllowedSlurmReasonTags []string `toml:"allowed_slurm_reason_tags"`

	// AutomationPolicy controls which drain reasons make a node eligible for
	// irregular-host checks and which markers show that automation owns a node.
	AutomationPolicy AutomationPolicy `toml:"automation_policy"`

	// DomainPolicy selects and groups hosts for the domain availability metric.
	DomainPolicy DomainPolicy `toml:"domain_policy"`

	// Node Routed Configuration
	NodeRoutedConfig NodeRoutedConfig `toml:"node_routed"`

	// DashboardConfig holds operator dashboard display settings.
	DashboardConfig DashboardConfig `toml:"dashboard"`

	// NVL Domains Configuration
	// NVLHostsPerDomain is the number of hosts required to consider a domain complete.
	// Set to 0 to disable NVL domains metric collection.
	NVLHostsPerDomain int `toml:"nvl_hosts_per_domain"`
	// NVLGPUPerHost is the number of GPUs per host, used to label the domain size
	// (e.g., 16 hosts * 4 GPUs = NVL64).
	NVLGPUPerHost int `toml:"nvl_gpu_per_host"`
}

// AutomationPolicy configures drain-reason eligibility and automation markers.
//
// A node's reason is eligible when it carries only tags from
// ModuleConfig.AllowedSlurmReasonTags, the same list scripts read through
// get_allowed_tags. Without that list, a reason is eligible unless it starts with
// one of ExcludedReasonPrefixes. ReasonMarkers are substrings that show
// automation owns a node; with none configured, the missing and residual marker
// checks are off.
type AutomationPolicy struct {
	ExcludedReasonPrefixes []string `toml:"excluded_reason_prefixes"`
	ReasonMarkers          []string `toml:"reason_markers"`
}

// DomainPolicy configures how hosts are selected, grouped into domains and
// counted as unavailable for the domain availability metric.
//
// HostnameLike is a SQL LIKE pattern. Hosts are grouped by the GroupPart-th
// field of the hostname split on GroupDelimiter; the metric is skipped while
// GroupDelimiter is empty. The unavailable patterns are case-insensitive
// PostgreSQL regular expressions matched against each Slurm state and
// reservation value; an empty pattern marks nothing unavailable.
type DomainPolicy struct {
	HostnameLike                  string `toml:"hostname_like"`
	GroupDelimiter                string `toml:"group_delimiter"`
	GroupPart                     int    `toml:"group_part"`
	UnavailableStatePattern       string `toml:"unavailable_state_pattern"`
	UnavailableReservationPattern string `toml:"unavailable_reservation_pattern"`
}

// DashboardConfig holds operator dashboard display settings.
//
// OverdueProviderThresholdHours controls the cutoff for the Overdue Provider
// Nodes gauge: a node is "overdue" once `now - assigned_at` exceeds this
// value. Default: 336 h (14 days).
type DashboardConfig struct {
	OverdueProviderThresholdHours int `toml:"overdue_provider_threshold_hours"`
}

// NodeRoutedConfig contains configuration for the node routed metrics.
type NodeRoutedConfig struct {
	ScheduleIntervalMinutes int      `toml:"schedule_interval_minutes"` // The interval at which the node routed workflow will be scheduled
	QueryWindowHours        int      `toml:"query_window_hours"`        // The window of time over which the node routed workflow will query for events
	TimeoutHours            int      `toml:"timeout_hours"`             // The maximum time a decision point should be made after it enters automation
	InitialEvents           []string `toml:"initial_events"`            // The event types that should be considered as the start of an automation decision path
	TerminateEvents         []string `toml:"terminate_events"`          // The event types that should be considered as the end of an automation decision path
}

func (mc *ModuleConfig) InitDefaults() {
	if mc.IntervalSecs <= 0 {
		mc.IntervalSecs = 5 * 60 // 5min
	}

	if mc.DomainPolicy.HostnameLike == "" {
		mc.DomainPolicy.HostnameLike = "%"
	}
	if mc.DomainPolicy.GroupPart == 0 {
		mc.DomainPolicy.GroupPart = 1
	}

	// Initialize node routed defaults config
	mc.NodeRoutedConfig.SetDefaults()

	// Initialize dashboard defaults
	mc.DashboardConfig.SetDefaults()
}

func (c *DashboardConfig) SetDefaults() {
	if c.OverdueProviderThresholdHours <= 0 {
		c.OverdueProviderThresholdHours = 14 * 24 // 2 weeks
	}
}

func (nc *NodeRoutedConfig) SetDefaults() {
	if nc.QueryWindowHours <= 0 {
		nc.QueryWindowHours = 12 // Default to 12 hours
	}

	if nc.TimeoutHours <= 0 {
		nc.TimeoutHours = 6 // Default to 6 hours
	} else if nc.TimeoutHours > nc.QueryWindowHours {
		// timeout window cannot be longer than the query window
		nc.TimeoutHours = nc.QueryWindowHours
	}

	if len(nc.InitialEvents) == 0 {
		nc.InitialEvents = []string{
			history.ENTERED_BREAKFIX,
			history.DIAGNOSED,
			history.VALIDATION,
			history.REPAIR,
		}
	}
	if len(nc.TerminateEvents) == 0 {
		nc.TerminateEvents = []string{
			history.EXITED_BREAKFIX,
			history.ASSIGNED_TO_OPERATOR,
			history.ASSIGNED_TO_PROVIDER,
			history.ASSIGNED_TO_ENGINEER,
			history.QUARANTINE,
		}
	}
}

func (mc ModuleConfig) Validate() error {
	if mc.DomainPolicy.GroupPart < 0 {
		return fmt.Errorf("domain policy: group_part must not be negative")
	}
	// The patterns run in PostgreSQL; compiling them here catches syntax errors at
	// config load instead of failing the domain metric query on every run.
	for key, pattern := range map[string]string{
		"unavailable_state_pattern":       mc.DomainPolicy.UnavailableStatePattern,
		"unavailable_reservation_pattern": mc.DomainPolicy.UnavailableReservationPattern,
	} {
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("domain policy: %s: %w", key, err)
		}
	}
	for _, marker := range mc.AutomationPolicy.ReasonMarkers {
		if marker == "" {
			return fmt.Errorf("automation policy: reason_markers must not contain empty strings")
		}
	}
	for _, prefix := range mc.AutomationPolicy.ExcludedReasonPrefixes {
		if prefix == "" {
			return fmt.Errorf("automation policy: excluded_reason_prefixes must not contain empty strings")
		}
	}
	for i := range mc.UnattendanceRules {
		_, err := ParseRule(mc.UnattendanceRules[i])
		if err != nil {
			return fmt.Errorf("unattendance config: %w", err)
		}
	}
	return nil
}
