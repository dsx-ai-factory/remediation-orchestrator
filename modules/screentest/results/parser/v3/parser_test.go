// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v3

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser/internal/fixtures"
)

func TestParse_Fixtures(t *testing.T) {
	t.Parallel()
	tests := []struct {
		file        string
		testType    string
		overall     bool
		total       int
		passed      int
		failed      int
		skipped     int
		rowStatuses []string
	}{
		{
			"veracity_snst.json", parser.TestTypeSNST, false, 3, 2, 1, 0,
			[]string{"PASSED", "PASSED", "FAILED"},
		},
		{
			"veracity_snst_errored.json", parser.TestTypeSNST, false, 1, 0, 0, 1,
			[]string{"ERRORED"},
		},
		{
			"veracity_snst_retry.json", parser.TestTypeSNST, true, 1, 1, 0, 0,
			[]string{"PASSED"},
		},
		{
			"veracity_mnst_bisection.json", parser.TestTypeMNST, false, 8, 3, 5, 0,
			[]string{"FAILED", "PASSED", "FAILED", "PASSED", "FAILED", "FAILED", "PASSED", "FAILED"},
		},
		{
			"valid8.json", parser.TestTypeUnknown, false, 4, 1, 2, 1,
			[]string{"FAILED", "FAILED", "PASSED", "SKIPPED"},
		},
		{
			"minimal.json", parser.TestTypeUnknown, false, 1, 0, 0, 1,
			[]string{"UNKNOWN"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.file, func(t *testing.T) {
			data := fixtures.LoadSchemaFixture(t, "3.0.0", "results/"+tc.file)
			res, err := NewParser().Parse(context.Background(), data, "run-1")
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}
			s := res.Summary
			if s.RunID != "run-1" {
				t.Errorf("RunID = %q, want run-1", s.RunID)
			}
			if s.SchemaVersion != "3.0.0" {
				t.Errorf("SchemaVersion = %q, want 3.0.0", s.SchemaVersion)
			}
			if s.TestTimestamp.IsZero() {
				t.Error("TestTimestamp is zero")
			}
			if s.ResultPath != "" {
				t.Errorf("ResultPath = %q, want empty", s.ResultPath)
			}
			if s.TestType != tc.testType {
				t.Errorf("TestType = %q, want %q", s.TestType, tc.testType)
			}
			if s.OverallPassed != tc.overall {
				t.Errorf("OverallPassed = %v, want %v", s.OverallPassed, tc.overall)
			}
			if s.TotalTests != tc.total || s.PassedTests != tc.passed ||
				s.FailedTests != tc.failed || s.SkippedTests != tc.skipped {
				t.Errorf("counts total/passed/failed/skipped = %d/%d/%d/%d, want %d/%d/%d/%d",
					s.TotalTests, s.PassedTests, s.FailedTests, s.SkippedTests,
					tc.total, tc.passed, tc.failed, tc.skipped)
			}
			var got []string
			for _, r := range res.Results {
				got = append(got, r.Status)
			}
			if !reflect.DeepEqual(got, tc.rowStatuses) {
				t.Errorf("row statuses = %v, want %v", got, tc.rowStatuses)
			}
		})
	}
}

// record builds a minimal 3.0.0 record around the given results JSON array.
func record(results string) []byte {
	return []byte(fmt.Sprintf(`{
  "schema_version": "3.0.0",
  "record_id": "rec-1",
  "correlation_id": "corr-1",
  "framework": {"name": "fw", "version": "1.2"},
  "started_at": "2026-01-02T03:04:05Z",
  "results": %s
}`, results))
}

func result(name, testType, state, status, nested string) string {
	entry := ""
	if testType != "" {
		entry = fmt.Sprintf(`"test_entry_point": {"reference": "r", "test_type": %q},`, testType)
	}
	st := ""
	if status != "" {
		st = fmt.Sprintf(`"status": %q,`, status)
	}
	if nested == "" {
		nested = "[]"
	}
	return fmt.Sprintf(`{"test_name": %q, %s "is_complete": true,
  "verdict": {%s "execution_state": %q},
  "nested_test_results": %s}`, name, entry, st, state, nested)
}

func parseInline(t *testing.T, results string) *parser.ParsedResult {
	t.Helper()
	res, err := NewParser().Parse(context.Background(), record(results), "run-x")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	return res
}

func TestParse_FixtureNodes(t *testing.T) {
	t.Parallel()
	load := func(t *testing.T, file string) []*parser.ParsedTest {
		t.Helper()
		data := fixtures.LoadSchemaFixture(t, "3.0.0", "results/"+file)
		res, err := NewParser().Parse(context.Background(), data, "r")
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		return res.Results
	}

	t.Run("bisection", func(t *testing.T) {
		rows := load(t, "veracity_mnst_bisection.json")
		if n := rows[0].Nodes; len(n) != 8 {
			t.Errorf("row 0 nodes = %d, want 8", len(n))
		} else {
			for _, node := range n {
				if node.HostStatus != nil {
					t.Errorf("row 0 node %s HostStatus = %q, want nil", node.Hostname, *node.HostStatus)
				}
			}
		}
		last := rows[len(rows)-1].Nodes
		if len(last) != 1 || last[0].Hostname != "n-07" || last[0].HostStatus == nil || *last[0].HostStatus != "FAILED" {
			t.Errorf("last row nodes = %+v, want n-07 FAILED", last)
		}
	})

	t.Run("valid8 cluster rows have no nodes", func(t *testing.T) {
		rows := load(t, "valid8.json")
		for _, i := range []int{2, 3} {
			if n := rows[i].Nodes; len(n) != 0 {
				t.Errorf("row %d nodes = %+v, want none", i, n)
			}
		}
	})

	t.Run("errored", func(t *testing.T) {
		rows := load(t, "veracity_snst_errored.json")
		n := rows[0].Nodes
		if len(n) != 1 || n[0].Hostname != "n-04" || n[0].HostStatus == nil || *n[0].HostStatus != "ERRORED" {
			t.Errorf("nodes = %+v, want n-04 ERRORED", n)
		}
	})
}

func TestParse_FlattensNestedDepthFirst(t *testing.T) {
	t.Parallel()
	c1a := result("c1a", "WLST", "COMPLETED", "PASS", "")
	c1 := result("c1", "MRST", "COMPLETED", "PASS", "["+c1a+"]")
	c2 := result("c2", "MNST", "COMPLETED", "PASS", "")
	parent := result("parent", "SNST", "COMPLETED", "PASS", "["+c1+","+c2+"]")

	res := parseInline(t, "["+parent+"]")

	var names []string
	for _, r := range res.Results {
		names = append(names, r.TestName)
	}
	want := []string{"parent", "c1", "c1a", "c2"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("names = %v, want %v", names, want)
	}
	if res.Summary.TestType != parser.TestTypeSNST {
		t.Errorf("TestType = %q, want SNST (parent label only)", res.Summary.TestType)
	}
	if res.Summary.TotalTests != 4 {
		t.Errorf("TotalTests = %d, want 4", res.Summary.TotalTests)
	}
}

func TestParse_MixedTopLevelTypesIsUnknown(t *testing.T) {
	t.Parallel()
	res := parseInline(t, "["+
		result("a", "SNST", "COMPLETED", "PASS", "")+","+
		result("b", "MNST", "COMPLETED", "PASS", "")+"]")
	if res.Summary.TestType != parser.TestTypeUnknown {
		t.Errorf("TestType = %q, want UNKNOWN", res.Summary.TestType)
	}
}

func TestParse_UnrecognizedTypeIsUnknown(t *testing.T) {
	t.Parallel()
	res := parseInline(t, "["+result("a", "validation-tests", "COMPLETED", "PASS", "")+"]")
	if res.Summary.TestType != parser.TestTypeUnknown {
		t.Errorf("TestType = %q, want UNKNOWN", res.Summary.TestType)
	}
}

func TestParse_CompletedWithoutStatusIsUnknown(t *testing.T) {
	t.Parallel()
	res := parseInline(t, "["+result("a", "SNST", "COMPLETED", "", "")+"]")
	if got := res.Results[0].Status; got != parser.StatusUnknown {
		t.Errorf("Status = %q, want UNKNOWN", got)
	}
	if res.Summary.SkippedTests != 1 || res.Summary.OverallPassed {
		t.Errorf("skipped = %d overall = %v, want 1/false", res.Summary.SkippedTests, res.Summary.OverallPassed)
	}
}

func TestParse_CancelledCountsAsSkipped(t *testing.T) {
	t.Parallel()
	res := parseInline(t, "["+result("a", "SNST", "CANCELLED", "", "")+"]")
	if got := res.Results[0].Status; got != parser.StatusCancelled {
		t.Errorf("Status = %q, want CANCELLED", got)
	}
	if res.Summary.SkippedTests != 1 {
		t.Errorf("SkippedTests = %d, want 1", res.Summary.SkippedTests)
	}
}

func TestParse_IncompleteIsUnknown(t *testing.T) {
	t.Parallel()
	data := record(`[{"test_name": "a", "is_complete": false,
  "verdict": {"status": "PASS", "execution_state": "COMPLETED"}}]`)
	res, err := NewParser().Parse(context.Background(), data, "r")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if got := res.Results[0].Status; got != parser.StatusUnknown {
		t.Errorf("Status = %q, want UNKNOWN", got)
	}
}

func TestParse_RowTimesAndRetry(t *testing.T) {
	t.Parallel()
	data := record(`[{"test_name": "a", "is_complete": true,
  "started_at": "2026-01-02T03:04:05Z", "ended_at": "2026-01-02T03:05:05Z",
  "verdict": {"status": "FAIL", "execution_state": "COMPLETED", "is_retryable": true}},
  {"test_name": "b", "is_complete": true,
  "verdict": {"status": "FAIL", "execution_state": "COMPLETED"}}]`)
	res, err := NewParser().Parse(context.Background(), data, "r")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	a, b := res.Results[0], res.Results[1]
	if a.StartTime == nil || a.EndTime == nil || a.Duration().Minutes() != 1 {
		t.Errorf("a times = %v..%v, want one minute apart", a.StartTime, a.EndTime)
	}
	if !a.RetryEligible || b.RetryEligible {
		t.Errorf("RetryEligible a/b = %v/%v, want true/false", a.RetryEligible, b.RetryEligible)
	}
	if b.StartTime != nil || b.EndTime != nil {
		t.Errorf("b times = %v/%v, want nil", b.StartTime, b.EndTime)
	}
}

func chain(n int) string {
	inner := ""
	for i := n; i >= 1; i-- {
		nested := ""
		if inner != "" {
			nested = "[" + inner + "]"
		}
		inner = result(fmt.Sprintf("r%d", i), "SNST", "COMPLETED", "PASS", nested)
	}
	return "[" + inner + "]"
}

// v2 allows maxSubtestDepth+1 levels (its walk starts at depth 0); v3 matches.
func TestParse_NestingLimit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		levels  int
		wantErr string
	}{
		{"at limit", maxNestingDepth + 1, ""},
		{"past limit", maxNestingDepth + 2, "nesting depth"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewParser().Parse(context.Background(), record(chain(tc.levels)), "r")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("err = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestParse_SummaryExtensions(t *testing.T) {
	t.Parallel()
	res := parseInline(t, "["+result("a", "SNST", "COMPLETED", "PASS", "")+"]")
	var ext struct {
		RecordID      string `json:"record_id"`
		CorrelationID string `json:"correlation_id"`
		Framework     struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"framework"`
	}
	if err := json.Unmarshal(res.Summary.Extensions, &ext); err != nil {
		t.Fatalf("Extensions not JSON: %v", err)
	}
	if ext.RecordID != "rec-1" || ext.CorrelationID != "corr-1" ||
		ext.Framework.Name != "fw" || ext.Framework.Version != "1.2" {
		t.Errorf("Extensions = %s", res.Summary.Extensions)
	}
}

func TestParse_Errors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"bad json", []byte("{")},
		{"wrong version", []byte(`{"schema_version": "2.0.0"}`)},
		{"bad started_at", []byte(strings.Replace(string(record("[]")), "2026-01-02T03:04:05Z", "nope", 1))},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewParser().Parse(context.Background(), tc.data, "r"); err == nil {
				t.Error("expected error")
			}
		})
	}
}

func TestSchemaVersion(t *testing.T) {
	t.Parallel()
	if got := NewParser().SchemaVersion(); got != "3.0.0" {
		t.Errorf("SchemaVersion() = %q, want 3.0.0", got)
	}
}

func TestParse_ArtifactReferences(t *testing.T) {
	t.Parallel()
	const art = `{"artifact_id": "a1", "name": "n", "location_uri": "s3://b/k", "artifact_type": "LOG"}`
	build := func(resultIDs, evidenceIDs string) []byte {
		return []byte(fmt.Sprintf(`{
  "schema_version": "3.0.0", "record_id": "rec-1", "correlation_id": "corr-1",
  "framework": {"name": "fw", "version": "1.2"},
  "started_at": "2026-01-02T03:04:05Z",
  "artifacts": [%s],
  "results": [{"test_name": "t", "is_complete": true,
    "test_entry_point": {"reference": "r", "test_type": "SNST"},
    "verdict": {"status": "PASS", "execution_state": "COMPLETED"},
    "artifact_ids": %s,
    "metrics": [{"name": "m", "value": 1.0, "evidence": {"artifact_ids": %s}}]}]
}`, art, resultIDs, evidenceIDs))
	}
	tests := []struct {
		name    string
		data    []byte
		wantErr string
	}{
		{"all resolve", build(`["a1"]`, `["a1"]`), ""},
		{"dangling via evidence", build(`["a1"]`, `["ghost"]`), `"ghost"`},
		{"dangling via result", build(`["ghost"]`, `[]`), `"ghost"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewParser().Parse(context.Background(), tc.data, "r")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), `result "t"`) {
				t.Errorf("err = %v, want naming result \"t\" and %s", err, tc.wantErr)
			}
		})
	}
}

func TestParse_FirmwareUniqueness(t *testing.T) {
	t.Parallel()
	gpu := func(pci, version string) string {
		return fmt.Sprintf(`{"component": "GPU_VBIOS", "version": %q, "component_identifier": {"target_id": %q, "target_id_type": "PCI_BUS_ID"}}`, version, pci)
	}
	withFirmware := func(name, firmware, nested string) string {
		if nested == "" {
			nested = "[]"
		}
		return fmt.Sprintf(`{"test_name": %q, "test_entry_point": {"reference": "r", "test_type": "SNST"}, "is_complete": true,
  "targets": [{"target_type": "NODE", "target_identifiers": [{"target_id": "n-01", "target_id_type": "HOSTNAME"}], "firmware": [%s]}],
  "metrics": [], "verdict": {"status": "PASS", "execution_state": "COMPLETED"}, "nested_test_results": %s}`, name, firmware, nested)
	}
	valid := `{"component": "BIOS", "version": "1.4.2"}, ` + gpu("0000:1b:00.0", "96.00.89.00.01") + `, ` + gpu("0000:1c:00.0", "96.00.89.00.02")
	tests := []struct {
		name    string
		results string
		want    []string
	}{
		{"distinct entries", "[" + withFirmware("t", valid, "") + "]", nil},
		{
			"the target's own entry twice",
			"[" + withFirmware("top", `{"component": "BIOS", "version": "1"}, {"component": "BIOS", "version": "2"}`, "") + "]",
			[]string{"appears twice", `"top"`},
		},
		{
			"one GPU twice in a nested result",
			"[" + withFirmware("parent", valid, "["+withFirmware("child", gpu("0000:1b:00.0", "1")+", "+gpu("0000:1b:00.0", "2"), "")+"]") + "]",
			[]string{"appears twice", `"child"`},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewParser().Parse(context.Background(), record(tc.results), "run-x")
			if tc.want == nil {
				if err != nil {
					t.Fatalf("Parse() error = %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("Parse() succeeded, want a duplicate firmware error")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("Parse() error = %v, want it to contain %q", err, w)
				}
			}
		})
	}
}
