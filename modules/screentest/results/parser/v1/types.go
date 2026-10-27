// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v1

import (
	v102 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/1.0.2"
)

// Schema version constants for 1.0.x family (v102 is validation/schemas/1.0.2).
const (
	SchemaVersion102 = v102.SchemaVersion
	SchemaVersion101 = "1.0.1"
	SchemaVersion100 = "1.0.0"
)

// Result status constants as defined in the 1.0.1 schema
// These map to the enum: ["PASS", "FAIL"] in result_entry.result
const (
	ResultPass = "PASS"
	ResultFail = "FAIL"
)

// KnownTestNames contains test identifiers extracted from commands in 1.0.x results.
// Schema 2.0+ includes an explicit test_name field, making this heuristic unnecessary.
//
// Order matters: more specific names must come first (e.g., "single_node_nccl_loopback" before "nccl_loopback" before "nccl")
// to ensure correct matching when test names share prefixes.
//
// Add new test names here when introducing new screen tests to the 1.0.x schema.
var KnownTestNames = []string{
	"single_node_nccl_loopback",
	"single_node_nccl",
	"nccl_loopback",
	"healthcheck",
	"multinccl",
	"multiperf",
	"nemotron",
	"nvssvt",
	"dcgmi",
	"nccl",
	"eud",
}

// RawResult is the top-level 1.0.x result (canonical: validation/schemas/1.0.2).
type RawResult = v102.Root

// ResultEntry, WfrunReport, ExtendedResults, TestSuite re-export schema types for parser API.
type (
	ResultEntry     = v102.ResultEntry
	WfrunReport     = v102.WfrunReport
	ExtendedResults = v102.ExtendedResults
	TestSuite       = v102.TestSuite
)

// HealthcheckResult matches schema definition "healthcheck_result" from 1.0.1 schema.
// Used for parsing extended_results entries that contain healthcheck failure details.
type HealthcheckResult struct {
	RunID        string                    `json:"run_id"`
	Hostname     string                    `json:"hostname"`
	Summary      string                    `json:"summary"`
	ChecksCount  int                       `json:"checks_count"`
	FailCount    int                       `json:"fail_count"`
	PassCount    int                       `json:"pass_count"`
	FailedChecks []string                  `json:"failed_checks,omitempty"`
	FailedDetail []HealthcheckFailedDetail `json:"failed_detail,omitempty"`
	PassedChecks []string                  `json:"passed_checks,omitempty"`
}

// HealthcheckFailedDetail represents a single failed healthcheck step.
// Part of the healthcheck_result.failed_detail array.
type HealthcheckFailedDetail struct {
	Name  string   `json:"name"`
	Error []string `json:"error"`
}

// NVSSVTFailureSummaryResult is used for parsing extended_results entries
// that contain NVSSVT FailureSummary data. This is not a direct schema definition
// but represents the structure observed in NVSSVT extended results.
type NVSSVTFailureSummaryResult struct {
	FailureSummary []NVSSVTFailureSummary `json:"FailureSummary,omitempty"`
}

// NVSSVTFailureSummary represents a single NVSSVT test failure.
// Part of the NVSSVT FailureSummary array in extended results.
type NVSSVTFailureSummary struct {
	TestName       string `json:"TestName"`
	FailureReasons string `json:"FailureReason(s)"`
}
