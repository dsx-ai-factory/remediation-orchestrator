// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

func TestMarshalDCGMTestOutputIncludesBoundedDirectEvidenceWithoutTransportMetadata(t *testing.T) {
	t.Parallel()

	startedAt := time.Date(2026, time.August, 29, 12, 34, 56, 0, time.UTC)
	var directEvidence DCGMExecutionEvidence
	if err := json.Unmarshal([]byte(`{
		"process_exit_code": 17,
		"stderr_summary": "synthetic diagnostic warning",
		"execution_directory": "/tmp/maestro-ssh/fake-run/fake-activity",
		"stdout_path": "/tmp/maestro-ssh/fake-run/fake-activity/cmd.out",
		"stderr_path": "/tmp/maestro-ssh/fake-run/fake-activity/cmd.err",
		"exit_code_path": "/tmp/maestro-ssh/fake-run/fake-activity/cmd.exit"
	}`), &directEvidence); err != nil {
		t.Fatalf("json.Unmarshal(direct evidence) error = %v", err)
	}
	encoded, err := marshalDCGMTestOutput(&DcgmValidationResult{
		Results: report.NewReport(report.Report{
			Result: "PASS", Category: "EUD", Message: "Diags done",
			Retryable: true, Schema: ResultsSchemaVersion,
		}),
		StartedAt: startedAt,
		Evidence:  &directEvidence,
	})
	if err != nil {
		t.Fatalf("marshalDCGMTestOutput() error = %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if got["started_at"] != "2026-08-29T12:34:56Z" {
		t.Errorf("started_at = %#v, want RFC3339 workflow time", got["started_at"])
	}
	if got["exit_code"] != float64(0) {
		t.Errorf("exit_code = %#v, want parser-derived semantic exit 0", got["exit_code"])
	}
	if got["test_name"] != "dcgmi" {
		t.Errorf("test_name = %#v, want explicit DCGM identity", got["test_name"])
	}
	evidence, ok := got["execution_evidence"].(map[string]any)
	if !ok {
		t.Fatalf("execution_evidence = %#v, want object", got["execution_evidence"])
	}
	if evidence["process_exit_code"] != float64(17) || evidence["stderr_summary"] != "synthetic diagnostic warning" {
		t.Errorf("execution_evidence = %#v, want raw exit and bounded stderr summary", evidence)
	}
	for _, field := range []string{"execution_directory", "stdout_path", "stderr_path", "exit_code_path"} {
		if _, exists := evidence[field]; exists {
			t.Errorf("execution_evidence contains generic SSH field %q: %#v", field, evidence)
		}
	}
	for _, field := range []string{"wfrun", "shoreline", "temporal"} {
		if _, exists := got[field]; exists {
			t.Errorf("direct output contains fabricated %s metadata: %s", field, encoded)
		}
	}
}

func TestMarshalDCGMTestOutputPreservesCompleteLegacyReport(t *testing.T) {
	t.Parallel()

	want := withReportMetadata(report.NewReport(report.Report{
		Result: "PASS", Category: "legacy", Message: "preserve metadata",

		Schema: "legacy-schema",
	}), map[string]any{"wfrun": map[string]any{"name": "dcgm", "trace": "fake-trace"}, "shoreline": map[string]any{"notebook_run_id": "fake-run"}, "temporal": map[string]any{"workflow_id": "fake-workflow"}})

	encoded, err := marshalDCGMTestOutput(&DcgmValidationResult{Results: want})
	if err != nil {
		t.Fatalf("marshalDCGMTestOutput() error = %v", err)
	}
	var got report.Report
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if !reflect.DeepEqual(reportWire(&got), reportWire(want)) {
		t.Errorf("legacy report = %#v, want complete %#v", got, want)
	}
}

func TestMarshalDCGMTestOutputDropsProducerExtensionsOnlyForDirectResults(t *testing.T) {
	const input = `{"result":"PASS","schema":"v1.5.0","opaque":{"integer":1234567890123456789},"wfrun":{"command":"legacy command"},"attempts":[{"attempt":2,"result":"PASS","message":"terminal","opaque":"producer extension"}]}`
	parsed, err := report.Parse([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	result := &DcgmValidationResult{Results: parsed}
	legacy, err := marshalDCGMTestOutput(result)
	if err != nil || string(legacy) != input {
		t.Fatalf("legacy=%s error=%v", legacy, err)
	}
	result.StartedAt = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	direct, err := marshalDCGMTestOutput(result)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(direct, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["opaque"] != nil || fields["wfrun"] != nil || string(fields["attempts"]) != `[{"attempt":2,"result":"PASS","message":"terminal","retryable":false}]` {
		t.Fatalf("direct=%s", direct)
	}
	unchanged, err := parsed.JSON()
	if err != nil || string(unchanged) != input {
		t.Fatalf("source report mutated=%s error=%v", unchanged, err)
	}
}
