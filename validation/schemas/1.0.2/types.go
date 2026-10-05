// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package v1 provides Go types for the 1.x screen test results schema (this directory: 1.0.2).
// The package name is version-agnostic; the import path carries the schema version.
package v1

import (
	"encoding/json"
	"fmt"
	"strings"
)

// SchemaVersion is the 1.0.2 schema version string.
const SchemaVersion = "1.0.2"

// Root is the top-level structure of 1.0.2 combined_results.json.
// Results and ExtendedResults are RawMessage for lazy parsing and to avoid pulling in all result_entry shapes.
type Root struct {
	ID              string                     `json:"id"`
	Name            string                     `json:"name"`
	DateTime        int64                      `json:"date_time"`
	Passed          bool                       `json:"passed"`
	Workflow        string                     `json:"workflow"`
	SchemaVersion   string                     `json:"schema_version,omitempty"`
	Members         []string                   `json:"members,omitempty"`
	MemberNames     []string                   `json:"member_names,omitempty"`
	FailedMembers   []string                   `json:"failed_members,omitempty"`
	Results         map[string]json.RawMessage `json:"results,omitempty"`
	ExtendedResults map[string]json.RawMessage `json:"extended_results,omitempty"`
}

// ResultEntry matches schema "result_entry" (result, category, message; optional shoreline, wfrun, raw_result).
type ResultEntry struct {
	Result    string          `json:"result"`
	Category  string          `json:"category"`
	Message   string          `json:"message"`
	Shoreline *RunInfo        `json:"shoreline,omitempty"`
	Wfrun     *WfrunReport    `json:"wfrun,omitempty"`
	RawResult json.RawMessage `json:"raw_result,omitempty"`
}

// RunInfo matches schema "shoreline_context".
type RunInfo struct {
	NodeID        string `json:"node_id"`
	ClusterName   string `json:"cluster_name"`
	NotebookID    string `json:"notebook_id"`
	NotebookRunID string `json:"notebook_run_id"`
}

// Timing is a single timing entry in wfrun_report.
type Timing struct {
	Name     string `json:"name"`
	Duration string `json:"duration"`
}

// WfrunReport matches schema "wfrun_report".
type WfrunReport struct {
	Name    string   `json:"name"`
	Image   string   `json:"image"`
	Command string   `json:"command"`
	Version string   `json:"version"`
	Start   string   `json:"start"`
	End     string   `json:"end"`
	Timings []Timing `json:"timings"`
	Trace   string   `json:"trace,omitempty"`
}

// NodesList parses a JSON "nodes" field that may be either an array of strings or a comma-separated string (MNST extended_results).
type NodesList []string

// UnmarshalJSON accepts either a JSON array of strings or a single comma-separated string.
func (n *NodesList) UnmarshalJSON(data []byte) error {
	var arr []string
	if err := json.Unmarshal(data, &arr); err == nil {
		*n = arr
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		*n = []string{}
		for _, node := range strings.Split(s, ",") {
			if trimmed := strings.TrimSpace(node); trimmed != "" {
				*n = append(*n, trimmed)
			}
		}
		return nil
	}
	return fmt.Errorf("nodes field must be either array of strings or comma-separated string")
}

// ExtendedResults represents extended_results.json for n^2 multinode tests (MNST).
type ExtendedResults struct {
	Nodes       NodesList   `json:"nodes"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Command     []string    `json:"command"`
	Tests       []Test      `json:"tests"`
	TestSuites  []TestSuite `json:"test_suites"`
	Passed      bool        `json:"passed,omitempty"`
}

// TestSuite represents a test suite containing node pair tests (mnst_test_suite).
// Command is RawMessage because schema allows type ["string", "array", "null"]; round-trips as-is.
type TestSuite struct {
	Nodes       []string        `json:"nodes"`
	Name        string          `json:"name"`
	Description *string         `json:"description"`
	Command     json.RawMessage `json:"command,omitempty"`
	Tests       []Test          `json:"tests"`
	TestSuites  []TestSuite     `json:"test_suites"`
	RawData     json.RawMessage `json:"raw_data,omitempty"`
	Values      *TestValues     `json:"values"`
	Passed      bool            `json:"passed"`
}

// Test represents an individual test result (mnst_test).
type Test struct {
	Name        string      `json:"name"`
	Description *string     `json:"description"`
	Constraint  *Constraint `json:"constraint"`
	Passed      bool        `json:"passed"`
	Reason      string      `json:"reason"`
}

// Constraint represents a test constraint (mnst_constraint).
type Constraint struct {
	Comparison string  `json:"comparison"`
	Value      float64 `json:"value"`
	Unit       string  `json:"unit"`
}

// TestValues represents performance metrics from iperf3 or similar (values in mnst_test_suite).
type TestValues struct {
	RxStart         float64 `json:"rx_start"`
	RxEnd           float64 `json:"rx_end"`
	RxSeconds       float64 `json:"rx_seconds"`
	RxBytes         int64   `json:"rx_bytes"`
	RxBitsPerSecond float64 `json:"rx_bits_per_second"`
	RxSender        bool    `json:"rx_sender"`
	TxStart         float64 `json:"tx_start"`
	TxEnd           float64 `json:"tx_end"`
	TxSeconds       float64 `json:"tx_seconds"`
	TxBytes         int64   `json:"tx_bytes"`
	TxBitsPerSecond float64 `json:"tx_bits_per_second"`
	TxSender        bool    `json:"tx_sender"`
}

// NodeFailureAnalysis is a computed analysis of node failures in an n^2 test matrix (not a schema type; used by validation).
type NodeFailureAnalysis struct {
	Node               string   `json:"node"`
	FailureCount       int      `json:"failure_count"`
	TotalTestCount     int      `json:"total_test_count"`
	FailureRate        float64  `json:"failure_rate"`
	FailedPartnerNodes []string `json:"failed_partner_nodes"`
}
