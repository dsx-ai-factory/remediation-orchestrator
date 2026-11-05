// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

type ObjectStore interface {
	CreateFile(ctx context.Context, path string, reader io.ReadCloser) (*scriptrt.File, error)
}

type validationActivities struct {
	objectstore ObjectStore
}

type aggregateResultsToFileArgs struct {
	ResultsDir string
	Workflow   string
	SrcFiles   []*scriptrt.File
	Target     string
	Members    []string
}

type aggregateResultsToFileResult struct {
	AggregatedResults *AggregatedResults
}

func (a *validationActivities) aggregateResultsToFile(ctx context.Context, args aggregateResultsToFileArgs) (*aggregateResultsToFileResult, error) {
	if args.ResultsDir == "" {
		return nil, fmt.Errorf("results directory is required")
	}

	extendedResults := make(map[string]json.RawMessage, len(args.SrcFiles))
	results := make(map[string]Result, len(args.SrcFiles))
	failureCount := 0
	passedCount := 0
	var messages []string
	var earliestStart string
	failingMembersSet := make(map[string]struct{})
	var failedResultDirs []string
	neverStartedDirs := make(map[string]struct{})

	for _, file := range args.SrcFiles {
		var filePassed *bool
		processResultFile := func() error {
			if file.Size == 0 {
				return nil
			}
			body, err := readFileBody(ctx, file)
			if err != nil {
				return fmt.Errorf("failed to read file %s: %w", file.Name, err)
			}
			if !json.Valid(body) {
				return nil
			}
			if strings.HasSuffix(file.Name, "/results.json") {
				p, err := processResultsJSON(body, file.Name, results, &messages, &earliestStart)
				if err != nil {
					return err
				}
				filePassed = &p
				return nil
			}
			if strings.HasSuffix(file.Name, "/extended_results.json") {
				neverStarted, err := processExtendedResultsJSON(body, file.Name, extendedResults, &messages, failingMembersSet)
				if neverStarted {
					neverStartedDirs[path.Dir(file.Name)] = struct{}{}
				}
				return err
			}
			// All other JSON files - store as raw message
			extendedResults[file.Name] = json.RawMessage(body)
			return nil
		}
		if err := processResultFile(); err != nil {
			return nil, err
		}
		// Only count pass/fail for results.json files we actually processed
		if strings.HasSuffix(file.Name, "/results.json") && filePassed != nil {
			if *filePassed {
				passedCount++
			} else {
				failureCount++
				failedResultDirs = append(failedResultDirs, path.Dir(file.Name))
			}
		}
	}

	notRun := len(failedResultDirs) > 0
	for _, dir := range failedResultDirs {
		if _, ok := neverStartedDirs[dir]; !ok {
			notRun = false
		}
	}

	// On total failure (no node passed) with no per-node failure data, treat all members as failed
	// so downstream logic can move them to failed reservation and record metrics. Do not use
	// "run did not pass" (failureCount > 0) here: when some passed and some failed we must not
	// mark all members as failed. A run whose every failure never started tested no member.
	if !notRun && passedCount == 0 && len(failingMembersSet) == 0 && len(args.Members) > 0 {
		if len(results) == 0 && len(extendedResults) == 0 {
			messages = append(messages, "No results produced (test may have crashed before any node ran)")
		} else {
			messages = append(messages, "All members failed (no per-member failure data)")
		}
		for _, m := range args.Members {
			failingMembersSet[m] = struct{}{}
		}
	}

	// Convert set to slice
	failingMembers := make([]string, 0, len(failingMembersSet))
	for member := range failingMembersSet {
		failingMembers = append(failingMembers, member)
	}

	aggregatedResults := &AggregatedResults{
		SchemaVersion:   SchemaVersion,
		Id:              args.Target,
		Name:            args.Target,
		Members:         args.Members,
		MemberNames:     args.Members,
		FailedMembers:   failingMembers,
		Workflow:        args.Workflow,
		Passed:          passedCount > 0 && failureCount == 0,
		NotRun:          notRun,
		Results:         results,
		ExtendedResults: extendedResults,
		Messages:        messages,
	}
	// Set epoch if earliestStart is available
	epoch := "0"
	if earliestStart != "" {
		t, err := time.Parse(time.RFC3339, earliestStart)
		if err == nil {
			aggregatedResults.DateTime = t.Unix()
			epoch = fmt.Sprintf("%d", aggregatedResults.DateTime)
		}
	}
	resultsFile := fmt.Sprintf("validation/results/%s/%s/%s/combined_results.json", args.ResultsDir, args.Target, epoch)
	fmt.Printf("[aggregateResultsToFile] uploading results file to: %s\n", resultsFile)

	data, err := json.MarshalIndent(aggregatedResults, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("failed to marshal combined results: %w", err)
	}

	createdFile, err := a.objectstore.CreateFile(ctx, resultsFile, io.NopCloser(bytes.NewReader(data)))
	if err != nil {
		return nil, fmt.Errorf("failed to upload results file: %w", err)
	}

	result := *aggregatedResults
	result.ResultsFile = createdFile
	// Clear results and extended results to keep activity return within Temporal payload limits
	result.Results = nil
	result.ExtendedResults = map[string]json.RawMessage{}
	return &aggregateResultsToFileResult{
		AggregatedResults: &result,
	}, nil
}

func readFileBody(ctx context.Context, file *scriptrt.File) ([]byte, error) {
	f, err := file.Open(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to open file: %w", err)
	}
	defer f.Close()
	return io.ReadAll(f)
}

// processResultsJSON returns the pass/fail for this file so callers can accumulate counts correctly.
func processResultsJSON(body []byte, fileName string, results map[string]Result, messages *[]string, earliestStart *string) (passed bool, err error) {
	var r Result
	if err := json.Unmarshal(body, &r); err != nil {
		return false, fmt.Errorf("failed to unmarshal results: %w", err)
	}
	r.RawResult = json.RawMessage(body)
	results[fileName] = r
	if r.Result == "PASS" {
		passed = true
	} else {
		passed = false
		*messages = append(*messages, r.Message)
	}
	start := r.WfRun.Start
	if start != "" && (*earliestStart == "" || start < *earliestStart) {
		*earliestStart = start
	}
	return passed, nil
}

// processExtendedResultsJSON processes extended_results.json files and performs node failure analysis.
// It reports whether the file shows a run that never started (see neverStarted).
func processExtendedResultsJSON(body []byte, fileName string, extendedResults map[string]json.RawMessage, messages *[]string, failingMembersSet map[string]struct{}) (bool, error) {
	var extResults ExtendedResults
	if err := json.Unmarshal(body, &extResults); err != nil {
		return false, fmt.Errorf("failed to unmarshal extended results from %s: %w", fileName, err)
	}

	extendedResults[fileName] = json.RawMessage(body)

	// Analyze node failures and add messages for nodes with failure rate > 50%
	failingNodes := GetFailingNodes(AnalyzeNodeFailures(&extResults), 0.5)
	if len(failingNodes) > 0 {
		for _, node := range failingNodes {
			msg := fmt.Sprintf("%s: node %s has %.2f%% failure rate (%d/%d tests failed)",
				extResults.Name, node.Node, node.FailureRate*100, node.FailureCount, node.TotalTestCount)
			*messages = append(*messages, msg)
			failingMembersSet[node.Node] = struct{}{}
		}
	}

	// Collect constraint failure reasons from nested test_suites/tests (e.g. NCCL throughput failures)
	if !extResults.Passed {
		*messages = append(*messages, collectTestFailureReasons(&extResults)...)
	}

	return neverStarted(&extResults), nil
}

// slurmAllocationRefused is what srun prints when Slurm refuses the job, for example
// "Unable to allocate resources: Requested nodes are busy" when a named node is drained.
const slurmAllocationRefused = "Unable to allocate resources"

// neverStarted reports whether every failing suite is one whose job Slurm refused, so the run
// measured nothing that failed. A single suite that started and failed makes it a real failure.
func neverStarted(extResults *ExtendedResults) bool {
	for _, t := range extResults.Tests {
		if !t.Passed {
			return false
		}
	}
	refused := 0
	var walk func(suites []TestSuite) bool
	walk = func(suites []TestSuite) bool {
		for _, s := range suites {
			if len(s.TestSuites) > 0 {
				if !walk(s.TestSuites) {
					return false
				}
				continue
			}
			if s.Passed {
				continue
			}
			if len(s.Tests) > 0 || !strings.Contains(suiteStderr(s.RawData), slurmAllocationRefused) {
				return false
			}
			refused++
		}
		return true
	}
	return walk(extResults.TestSuites) && refused > 0
}

// suiteStderr yields "" for missing or unreadable raw data, so a suite whose output cannot be
// read is never taken for a refused one and the run stays a failure.
func suiteStderr(raw json.RawMessage) string {
	var out struct {
		Stderr string `json:"stderr"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &out) != nil {
		return ""
	}
	return out.Stderr
}

// collectTestFailureReasons walks nested test_suites and collects failed test reasons
// (e.g. "636.44Gb/s < 675Gb/s") so NCCL and similar runs surface specific failures instead of generic exit code.
func collectTestFailureReasons(extResults *ExtendedResults) []string {
	var out []string
	var walk func(suites []TestSuite, path string)
	walk = func(suites []TestSuite, path string) {
		for _, s := range suites {
			p := path
			if p != "" {
				p += " / "
			}
			p += s.Name
			for _, t := range s.Tests {
				if !t.Passed && t.Reason != "" {
					out = append(out, fmt.Sprintf("%s: %s — %s: %s", extResults.Name, p, t.Name, t.Reason))
				}
			}
			walk(s.TestSuites, p)
		}
	}
	walk(extResults.TestSuites, "")
	return out
}

// AnalyzeNodeFailures analyzes an n^2 test matrix to identify which nodes are most likely failing.
// Results are sorted by failure rate (descending), then by failure count (descending).
func AnalyzeNodeFailures(extResults *ExtendedResults) []NodeFailureAnalysis {
	nodeFailures := make(map[string]*NodeFailureAnalysis)

	// Initialize all nodes
	for _, node := range extResults.Nodes {
		nodeFailures[node] = &NodeFailureAnalysis{
			Node:               node,
			FailedPartnerNodes: []string{},
		}
	}

	// Analyze each test suite (node pair)
	for _, suite := range extResults.TestSuites {
		if len(suite.Nodes) != 2 {
			continue
		}

		// Track test participation and failures for both nodes
		for i, node := range suite.Nodes {
			partner := suite.Nodes[1-i]
			analysis := nodeFailures[node]
			if analysis == nil {
				continue
			}
			analysis.TotalTestCount++
			if !suite.Passed {
				analysis.FailureCount++
				analysis.FailedPartnerNodes = append(analysis.FailedPartnerNodes, partner)
			}
		}
	}

	// Calculate failure rates and collect results
	results := make([]NodeFailureAnalysis, 0, len(nodeFailures))
	for _, analysis := range nodeFailures {
		if analysis.TotalTestCount > 0 {
			analysis.FailureRate = float64(analysis.FailureCount) / float64(analysis.TotalTestCount)
		}
		results = append(results, *analysis)
	}

	// Sort by failure rate (descending), then by failure count (descending)
	sort.Slice(results, func(i, j int) bool {
		if results[i].FailureRate != results[j].FailureRate {
			return results[i].FailureRate > results[j].FailureRate
		}
		return results[i].FailureCount > results[j].FailureCount
	})

	return results
}

// GetFailingNodes returns nodes with failure rate above the specified threshold (0.0-1.0)
func GetFailingNodes(analysis []NodeFailureAnalysis, threshold float64) []NodeFailureAnalysis {
	var failing []NodeFailureAnalysis
	for _, a := range analysis {
		if a.FailureRate > threshold {
			failing = append(failing, a)
		}
	}
	return failing
}

// AnalyzeExtendedResults parses and analyzes extended results from raw JSON
func AnalyzeExtendedResults(rawData json.RawMessage) (*ExtendedResults, []NodeFailureAnalysis, error) {
	var extResults ExtendedResults
	if err := json.Unmarshal(rawData, &extResults); err != nil {
		return nil, nil, fmt.Errorf("failed to unmarshal extended results: %w", err)
	}
	return &extResults, AnalyzeNodeFailures(&extResults), nil
}
