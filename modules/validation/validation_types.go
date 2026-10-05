// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package validation

import (
	"encoding/json"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

const SchemaVersion = "1.0.2"

type RunInfo struct {
	NodeId        string `json:"node_id"`
	ClusterName   string `json:"cluster_name"`
	NotebookId    string `json:"notebook_id"`
	NotebookRunId string `json:"notebook_run_id"`
}

type Timing struct {
	Name     string `json:"name"`
	Duration string `json:"duration"`
}

type WfRun struct {
	Name    string   `json:"name"`
	Image   string   `json:"image"`
	Command string   `json:"command"`
	Version string   `json:"version"`
	Start   string   `json:"start"`
	End     string   `json:"end"`
	Timings []Timing `json:"timings"`
	Trace   string   `json:"trace"`
}
type Result struct {
	Result    string          `json:"result"`
	Category  string          `json:"category"`
	Message   string          `json:"message"`
	RunInfo   RunInfo         `json:"shoreline"`
	WfRun     WfRun           `json:"wfrun"`
	RawResult json.RawMessage `json:"raw_result"`
}

type AggregatedResults struct {
	Id              string                     `json:"id"`
	SchemaVersion   string                     `json:"schema_version"`
	Workflow        string                     `json:"workflow"`
	Name            string                     `json:"name"`
	Members         []string                   `json:"members"`
	MemberNames     []string                   `json:"member_names"`
	FailedMembers   []string                   `json:"failed_members"`
	DateTime        int64                      `json:"date_time"`
	Passed          bool                       `json:"passed"`
	ResultsFile     *scriptrt.File             `json:"results_file"`
	Messages        []string                   `json:"messages"`
	Results         map[string]Result          `json:"results,omitempty"`
	ExtendedResults map[string]json.RawMessage `json:"extended_results,omitempty"`
}

func (a *AggregatedResults) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":             scriptrt.MakeStarValue("The ID of the target", a.Id),
		"schema_version": scriptrt.MakeStarValue("The schema version of the results", a.SchemaVersion),
		"workflow":       scriptrt.MakeStarValue("The workflow that was run", a.Workflow),
		"name":           scriptrt.MakeStarValue("The name of the target", a.Name),
		"members":        scriptrt.MakeStarValue("The members of the target", a.Members),
		"member_names":   scriptrt.MakeStarValue("The names of the members", a.MemberNames),
		"failed_members": scriptrt.MakeStarValue("The members that failed validation", a.FailedMembers),
		"date_time":      scriptrt.MakeStarValue("The date and time of the run", a.DateTime),
		"passed":         scriptrt.MakeStarValue("Whether the target passed", a.Passed),
		"results_file":   scriptrt.MakeStarValue("The file containing the results", a.ResultsFile),
		"messages":       scriptrt.MakeStarValue("The messages from the results", a.Messages),
	}
}

// ExtendedResults represents the structure of extended_results.json for n^2 multinode tests
type ExtendedResults struct {
	Nodes       []string    `json:"nodes"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Command     []string    `json:"command"`
	Tests       []Test      `json:"tests"`
	TestSuites  []TestSuite `json:"test_suites"`
	Passed      bool        `json:"passed,omitempty"`
}

// UnmarshalJSON handles nodes field as either string (comma-separated) or array
func (e *ExtendedResults) UnmarshalJSON(data []byte) error {
	type Alias ExtendedResults
	aux := &struct {
		Nodes json.RawMessage `json:"nodes"`
		*Alias
	}{
		Alias: (*Alias)(e),
	}

	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}

	// Try to unmarshal as array first
	var nodeArray []string
	if err := json.Unmarshal(aux.Nodes, &nodeArray); err == nil {
		e.Nodes = nodeArray
		return nil
	}

	// Try as comma-separated string
	var nodeString string
	if err := json.Unmarshal(aux.Nodes, &nodeString); err == nil {
		e.Nodes = []string{}
		for _, node := range strings.Split(nodeString, ",") {
			if trimmed := strings.TrimSpace(node); trimmed != "" {
				e.Nodes = append(e.Nodes, trimmed)
			}
		}
		return nil
	}

	return nil
}

// TestSuite represents a test suite containing node pair tests
type TestSuite struct {
	Nodes       []string        `json:"nodes"`
	Name        string          `json:"name"`
	Description *string         `json:"description"`
	Command     string          `json:"command"`
	Tests       []Test          `json:"tests"`
	TestSuites  []TestSuite     `json:"test_suites"`
	RawData     json.RawMessage `json:"raw_data,omitempty"`
	Values      *TestValues     `json:"values"`
	Passed      bool            `json:"passed"`
}

// Test represents an individual test result
type Test struct {
	Name        string      `json:"name"`
	Description *string     `json:"description"`
	Constraint  *Constraint `json:"constraint"`
	Passed      bool        `json:"passed"`
	Reason      string      `json:"reason"`
}

// Constraint represents a test constraint
type Constraint struct {
	Comparison string  `json:"comparison"`
	Value      float64 `json:"value"`
	Unit       string  `json:"unit"`
}

// TestValues represents performance metrics from iperf3 or similar tests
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

// NodeFailureAnalysis contains information about node failures in an n^2 test matrix
type NodeFailureAnalysis struct {
	Node               string   `json:"node"`
	FailureCount       int      `json:"failure_count"`
	TotalTestCount     int      `json:"total_test_count"`
	FailureRate        float64  `json:"failure_rate"`
	FailedPartnerNodes []string `json:"failed_partner_nodes"`
}
