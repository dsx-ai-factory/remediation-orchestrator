// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"fmt"
	"time"
)

// DynamicThreshold is one row of the screentest_dynamic_thresholds table.
// HardwareConfig and SoftwareConfig are NULL for global thresholds and set
// together for per-config thresholds — the unique active-row index uses
// NULLS NOT DISTINCT so one global row coexists with N per-config rows per
// (test_name, metric_name).
type DynamicThreshold struct {
	ID             int64      `db:"id"`
	TestName       string     `db:"test_name"`
	MetricName     string     `db:"metric_name"`
	HardwareConfig *string    `db:"hardware_config"`
	SoftwareConfig *string    `db:"software_config"`
	ThresholdMin   *float64   `db:"threshold_min"`
	ThresholdMax   *float64   `db:"threshold_max"`
	Unit           *string    `db:"unit"`
	SampleCount    *int       `db:"sample_count"`
	SampleMean     *float64   `db:"sample_mean"`
	SampleStdDev   *float64   `db:"sample_stddev"`
	Active         bool       `db:"active"`
	GeneratedAt    time.Time  `db:"generated_at"`
	ExpiresAt      *time.Time `db:"expires_at"`
	CreatedBy      string     `db:"created_by"`
	Notes          *string    `db:"notes"`
	CreatedAt      time.Time  `db:"created_at"`
	UpdatedAt      time.Time  `db:"updated_at"`
}

// Validate checks that the DynamicThreshold satisfies the invariants enforced
// in the schema CHECK clauses plus the contract that at least one of
// ThresholdMin / ThresholdMax is set. Both HardwareConfig and SoftwareConfig
// being nil is valid (global threshold); both being set is valid (per-config
// threshold); exactly one set is rejected because the NULLS NOT DISTINCT
// unique index would not catch a partially-keyed row.
func (t *DynamicThreshold) Validate() error {
	if t.TestName == "" {
		return fmt.Errorf("%w: TestName cannot be empty", ErrInvalidInput)
	}
	if t.MetricName == "" {
		return fmt.Errorf("%w: MetricName cannot be empty", ErrInvalidInput)
	}
	if t.ThresholdMin == nil && t.ThresholdMax == nil {
		return fmt.Errorf("%w: at least one of ThresholdMin or ThresholdMax must be set", ErrInvalidInput)
	}
	if (t.HardwareConfig == nil) != (t.SoftwareConfig == nil) {
		return fmt.Errorf("%w: HardwareConfig and SoftwareConfig must both be set or both be nil", ErrInvalidInput)
	}
	if t.CreatedBy == "" {
		return fmt.Errorf("%w: CreatedBy cannot be empty", ErrInvalidInput)
	}
	if t.GeneratedAt.IsZero() {
		return fmt.Errorf("%w: GeneratedAt cannot be zero", ErrInvalidInput)
	}
	return nil
}

// ConfigPair identifies a single (hw_config, sw_config) tuple used to scope
// the compare endpoint and the GetAvailableConfigPairs /
// GetMetricAggregatesForConfigs store methods. Both fields are required and
// non-empty; the handler rejects any param that violates that.
type ConfigPair struct {
	HardwareConfig string `db:"hardware_config" json:"hw_config"`
	SoftwareConfig string `db:"software_config" json:"sw_config"`
}

// MetricAggregate is one row returned by Store.GetMetricAggregates: per-group
// summary statistics over historical metric observations. HardwareConfig and
// SoftwareConfig are both nil for the global aggregate; both set for the
// per-config aggregate.
type MetricAggregate struct {
	TestName       string  `db:"test_name" json:"test_name"`
	MetricName     string  `db:"metric_name" json:"metric_name"`
	HardwareConfig *string `db:"hardware_config" json:"hardware_config,omitempty"`
	SoftwareConfig *string `db:"software_config" json:"software_config,omitempty"`
	Mean           float64 `db:"mean" json:"mean"`
	StdDev         float64 `db:"stddev" json:"stddev"`
	SampleCount    int64   `db:"sample_count" json:"sample_count"`
	Unit           *string `db:"unit" json:"unit,omitempty"`
}

// OutlierResult is one metric observation that falls outside the active
// threshold for its (test_name, metric_name [, hardware_config,
// software_config]) group. Hostname is *string because per-test metrics
// (e.g. MNST aggregates) are stored with hostname=NULL.
type OutlierResult struct {
	Hostname       *string   `db:"hostname"        json:"hostname"`
	TestName       string    `db:"test_name"       json:"test_name"`
	MetricName     string    `db:"metric_name"     json:"metric_name"`
	HardwareConfig *string   `db:"hardware_config" json:"hardware_config"`
	SoftwareConfig *string   `db:"software_config" json:"software_config"`
	Value          float64   `db:"value"           json:"value"`
	ThresholdMin   *float64  `db:"threshold_min"   json:"threshold_min"`
	ThresholdMax   *float64  `db:"threshold_max"   json:"threshold_max"`
	Unit           *string   `db:"unit"            json:"unit"`
	RunID          string    `db:"run_id"          json:"run_id"`
	Timestamp      time.Time `db:"timestamp"       json:"timestamp"`
}
