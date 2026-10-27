// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sniff

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Starlark hands the dispatcher's observations over as lists of dicts. The
// functions here turn those into typed activity arguments and reject anything
// unexpected: the dispatcher is a controlled caller, so an unknown key or a
// wrongly typed value is a bug to surface, not input to tolerate.

// ParseOccurredAt parses the RFC3339 tick time the dispatcher passes.
func ParseOccurredAt(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, fmt.Errorf("occurred_at is required")
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("occurred_at %q is not RFC3339: %w", s, err)
	}
	return t, nil
}

// BuildRecordCoverageArgs converts the Starlark-side rows and launches into
// RecordCoverageArgs and validates them, so a malformed tick fails in the
// workflow before an activity is scheduled.
func BuildRecordCoverageArgs(testName, occurredAt string, rows, launches []map[string]any) (*RecordCoverageArgs, error) {
	at, err := ParseOccurredAt(occurredAt)
	if err != nil {
		return nil, err
	}
	args := &RecordCoverageArgs{TestName: testName, OccurredAt: at}
	for i, m := range rows {
		row, err := coverageRowFromDict(m)
		if err != nil {
			return nil, fmt.Errorf("row %d: %w", i, err)
		}
		args.Rows = append(args.Rows, row)
	}
	for i, m := range launches {
		launch, err := launchOutcomeFromDict(m)
		if err != nil {
			return nil, fmt.Errorf("launch %d: %w", i, err)
		}
		args.Launches = append(args.Launches, launch)
	}
	if err := validateCoverageArgs(*args); err != nil {
		return nil, err
	}
	return args, nil
}

var (
	coverageRowKeys   = []string{"hostname", "disposition", "bucket", "datacenter_node_id", "eligibility_reason", "latest_verdict", "latest_verdict_at"}
	launchOutcomeKeys = []string{"hostname", "workflow_id", "run_id", "error", "dry_run"}
)

func coverageRowFromDict(m map[string]any) (CoverageRow, error) {
	if err := rejectUnknownKeys(m, coverageRowKeys); err != nil {
		return CoverageRow{}, err
	}
	var row CoverageRow
	var err error
	if row.Hostname, err = field[string](m, "hostname"); err != nil {
		return CoverageRow{}, err
	}
	disposition, err := field[string](m, "disposition")
	if err != nil {
		return CoverageRow{}, err
	}
	row.Disposition = Disposition(disposition)
	if row.Bucket, err = field[string](m, "bucket"); err != nil {
		return CoverageRow{}, err
	}
	if row.DatacenterNodeID, err = field[string](m, "datacenter_node_id"); err != nil {
		return CoverageRow{}, err
	}
	if row.EligibilityReason, err = field[string](m, "eligibility_reason"); err != nil {
		return CoverageRow{}, err
	}
	verdict, err := field[string](m, "latest_verdict")
	if err != nil {
		return CoverageRow{}, err
	}
	row.LatestVerdict = Verdict(verdict)
	verdictAt, err := field[string](m, "latest_verdict_at")
	if err != nil {
		return CoverageRow{}, err
	}
	if verdictAt != "" {
		at, err := time.Parse(time.RFC3339Nano, verdictAt)
		if err != nil {
			return CoverageRow{}, fmt.Errorf("latest_verdict_at %q is not RFC3339: %w", verdictAt, err)
		}
		row.LatestVerdictAt = &at
	}
	return row, nil
}

func launchOutcomeFromDict(m map[string]any) (LaunchOutcome, error) {
	if err := rejectUnknownKeys(m, launchOutcomeKeys); err != nil {
		return LaunchOutcome{}, err
	}
	var launch LaunchOutcome
	var err error
	if launch.Hostname, err = field[string](m, "hostname"); err != nil {
		return LaunchOutcome{}, err
	}
	if launch.WorkflowID, err = field[string](m, "workflow_id"); err != nil {
		return LaunchOutcome{}, err
	}
	if launch.RunID, err = field[string](m, "run_id"); err != nil {
		return LaunchOutcome{}, err
	}
	if launch.Error, err = field[string](m, "error"); err != nil {
		return LaunchOutcome{}, err
	}
	if launch.DryRun, err = field[bool](m, "dry_run"); err != nil {
		return LaunchOutcome{}, err
	}
	return launch, nil
}

// rejectUnknownKeys walks the keys in sorted order: this runs inside workflow
// code through the Starlark binding, so the error text has to come out the
// same on replay.
func rejectUnknownKeys(m map[string]any, allowed []string) error {
	var unknown []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if !slices.Contains(allowed, k) {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("unknown key(s) %s; allowed: %s", strings.Join(unknown, ", "), strings.Join(allowed, ", "))
	}
	return nil
}

// field returns the value at key as a T, or T's zero value when the key is
// absent or None. A value of any other type is an error naming both types.
func field[T any](m map[string]any, key string) (T, error) {
	var zero T
	v, ok := m[key]
	if !ok || v == nil {
		return zero, nil
	}
	t, ok := v.(T)
	if !ok {
		return zero, fmt.Errorf("%s must be a %T, got %T", key, zero, v)
	}
	return t, nil
}
