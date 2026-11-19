// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package v3 parses screen-test-results 3.0.0 records into the storage-agnostic
// parser types.
package v3

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	schemav3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

// maxNestingDepth bounds nested_test_results recursion so a hostile payload
// cannot exhaust the stack. A top-level result is depth 0, as in v2, so
// maxNestingDepth+1 levels are accepted.
const maxNestingDepth = 20

// Parser implements the parser interface for schema versions 3.x.
type Parser struct{}

// NewParser creates a Parser for schema versions 3.x.
func NewParser() *Parser {
	return &Parser{}
}

// SchemaVersion returns the schema version the parser supports.
func (p *Parser) SchemaVersion() string {
	return schemav3.SchemaVersion300
}

// Parse parses a 3.x results record into a ParsedResult.
func (p *Parser) Parse(ctx context.Context, data []byte, runID string) (*parser.ParsedResult, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("data cannot be nil or empty")
	}
	var raw schemav3.RawResult
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("failed to unmarshal JSON: %w", err)
	}
	if !strings.HasPrefix(raw.SchemaVersion, "3.") {
		return nil, fmt.Errorf("expected schema_version 3.x, got %q", raw.SchemaVersion)
	}

	startedAt, err := time.Parse(time.RFC3339, raw.StartedAt)
	if err != nil {
		return nil, fmt.Errorf("failed to parse started_at %q: %w", raw.StartedAt, err)
	}

	flat, err := flatten(raw.Results)
	if err != nil {
		return nil, err
	}
	// JSON Schema cannot reject one component instance listed twice, so the
	// record's validation leaves that to its readers.
	for _, f := range flat {
		for i, t := range f.res.Targets {
			if firmwareErr := schemav3.CheckFirmwareUnique(t.Firmware); firmwareErr != nil {
				return nil, fmt.Errorf("result %q target %d: %w", f.res.TestName, i, firmwareErr)
			}
		}
	}

	rows := make([]*parser.ParsedTest, 0, len(flat))
	for _, f := range flat {
		row, rowErr := buildRow(f.res, startedAt)
		if rowErr != nil {
			return nil, fmt.Errorf("result %q: %w", f.res.TestName, rowErr)
		}
		rows = append(rows, row)
	}
	// Storage links artifacts to results by ID. A dangling reference is bad
	// input, so it fails here as a parse error and is not retried as a store
	// error.
	known := make(map[string]bool, len(raw.Artifacts))
	for _, a := range raw.Artifacts {
		known[a.ArtifactID] = true
	}
	for i, row := range rows {
		for _, id := range row.ArtifactIDs {
			if !known[id] {
				return nil, fmt.Errorf("result %q references unknown artifact_id %q", flat[i].res.TestName, id)
			}
		}
	}

	summary, err := buildSummary(&raw, runID, startedAt, flat, rows)
	if err != nil {
		return nil, err
	}
	return &parser.ParsedResult{Summary: summary, Results: rows, Artifacts: recordArtifacts(raw.Artifacts)}, nil
}

type flatResult struct {
	res *schemav3.Result
	// Only top-level results decide the summary's test_type and overall_passed.
	topLevel bool
}

// flatten keeps each parent ahead of its children so a bisection's rows read in
// the order the run narrowed down the culprit.
func flatten(results []schemav3.Result) ([]flatResult, error) {
	var out []flatResult
	var walk func(rs []schemav3.Result, depth int) error
	walk = func(rs []schemav3.Result, depth int) error {
		if len(rs) > 0 && depth > maxNestingDepth {
			return fmt.Errorf("nested_test_results exceeds maximum nesting depth of %d", maxNestingDepth)
		}
		for i := range rs {
			out = append(out, flatResult{res: &rs[i], topLevel: depth == 0})
			if err := walk(rs[i].NestedTestResults, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(results, 0); err != nil {
		return nil, err
	}
	return out, nil
}

// buildRow maps one result. recordStart stamps metrics of a result that has not
// ended.
func buildRow(r *schemav3.Result, recordStart time.Time) (*parser.ParsedTest, error) {
	start, err := optionalTime(r.StartedAt)
	if err != nil {
		return nil, fmt.Errorf("started_at: %w", err)
	}
	end, err := optionalTime(r.EndedAt)
	if err != nil {
		return nil, fmt.Errorf("ended_at: %w", err)
	}
	retryable := r.Verdict != nil && r.Verdict.IsRetryable != nil && *r.Verdict.IsRetryable
	status := resultStatus(r)
	hosts := resultHosts(r.Targets)
	occurredAt := end
	if occurredAt == nil {
		occurredAt = &recordStart
	}
	metrics, err := resultMetrics(r, hosts, occurredAt)
	if err != nil {
		return nil, err
	}
	var failures []parser.ParsedFailure
	if f := resultFailure(r, status); f != nil {
		failures = []parser.ParsedFailure{*f}
	}
	return &parser.ParsedTest{
		TestName:      r.TestName,
		Status:        status,
		RetryEligible: retryable,
		StartTime:     start,
		EndTime:       end,
		Nodes:         resultNodes(hosts, status),
		Failures:      failures,
		Metrics:       metrics,
		ArtifactIDs:   resultArtifactIDs(r),
	}, nil
}

// optionalTime treats an absent timestamp as valid, since a result still in
// flight has no ended_at. Only a malformed timestamp is an error.
func optionalTime(s string) (*time.Time, error) {
	if s == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil, fmt.Errorf("failed to parse %q: %w", s, err)
	}
	return &t, nil
}

// summaryExtensions carries the identifiers needed to trace a stored run back
// to its source record.
type summaryExtensions struct {
	RecordID      string             `json:"record_id"`
	CorrelationID string             `json:"correlation_id"`
	Framework     schemav3.Framework `json:"framework"`
}

func buildSummary(raw *schemav3.RawResult, runID string, startedAt time.Time, flat []flatResult, rows []*parser.ParsedTest) (*parser.ParsedSummary, error) {
	ext, err := json.Marshal(summaryExtensions{
		RecordID:      raw.RecordID,
		CorrelationID: raw.CorrelationID,
		Framework:     raw.Framework,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal extensions: %w", err)
	}

	s := &parser.ParsedSummary{
		RunID:         runID,
		TestTimestamp: startedAt,
		SchemaVersion: raw.SchemaVersion,
		TotalTests:    len(rows),
		Extensions:    ext,
	}
	var top []*schemav3.Result
	allTopPassed := true
	for i, f := range flat {
		status := rows[i].Status
		if f.topLevel {
			top = append(top, f.res)
			if status != parser.StatusPassed {
				allTopPassed = false
			}
		}
		switch status {
		case parser.StatusPassed:
			s.PassedTests++
		case parser.StatusFailed:
			s.FailedTests++
		default:
			s.SkippedTests++
		}
	}
	s.OverallPassed = len(top) > 0 && allTopPassed
	s.TestType = summaryTestType(top)
	return s, nil
}
