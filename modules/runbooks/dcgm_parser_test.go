// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"embed"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

//go:embed testdata/dcgm_diag/*.tst
var dcgmDiagnosticFixtures embed.FS

const dcgmWarningArrayOutput = `{"DCGM Diagnostic":{"test_categories":[{"category":"Fake deployment","tests":[]},{"category":"Fake hardware","tests":[{"name":"Fake diagnostic","results":[{"status":"Fail","entity_group":"GPU","entity_id":0,"warnings":[{"warning":"synthetic entity warning","error_id":7}]}],"test_summary":{"status":"Fail","warnings":[{"warning":"synthetic summary warning"},{"warning":"another summary warning"}]}}]}]}}`

func TestParseDCGMDiagnosticOutputArrayWarningsWithSummary(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		output      string
		wantResult  string
		wantDetails []string
	}{
		{
			name:        "entity and summary failures retain their warnings",
			output:      dcgmWarningArrayOutput,
			wantResult:  "FAIL",
			wantDetails: []string{"entity_id=0", "synthetic entity warning", "synthetic summary warning", "another summary warning"},
		},
		{
			name:        "summary failure with a passing entity",
			output:      strings.Replace(dcgmWarningArrayOutput, `"status":"Fail"`, `"status":"Pass"`, 1),
			wantResult:  "FAIL",
			wantDetails: []string{"TestSummary(", "synthetic entity warning", "synthetic summary warning"},
		},
		{
			name:        "empty entity warning array with a summary failure",
			output:      strings.Replace(dcgmWarningArrayOutput, `[{"warning":"synthetic entity warning","error_id":7}]`, "[]", 1),
			wantResult:  "FAIL",
			wantDetails: []string{"synthetic summary warning", "another summary warning"},
		},
		{
			name:        "passing results with array warnings remain passing",
			output:      strings.ReplaceAll(dcgmWarningArrayOutput, `"status":"Fail"`, `"status":"Pass"`),
			wantResult:  "PASS",
			wantDetails: []string{"Diags done"},
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got := parseDCGMDiagnosticOutput(test.output, 2)
			if got.Result != test.wantResult || got.Category != "EUD" || got.Retryable != (test.wantResult == "PASS") {
				t.Fatalf("classification = %#v, want %s/EUD with terminal failures", got, test.wantResult)
			}
			for _, detail := range test.wantDetails {
				if !strings.Contains(got.Message, detail) {
					t.Errorf("message = %q, missing %q", got.Message, detail)
				}
			}
		})
	}
}

func TestDCGMCustomUnmarshalErrorsIncludeStructureContext(t *testing.T) {
	t.Parallel()

	var envelope dcgmDiagnosticEnvelope
	err := json.Unmarshal([]byte(`{"DCGM Diagnostic":{"test_categories":{}}}`), &envelope)
	if err == nil {
		t.Fatal("json.Unmarshal() error = nil, want invalid diagnostic document error")
	}
	if !strings.Contains(err.Error(), "decode DCGM diagnostic document exact fields") {
		t.Errorf("json.Unmarshal() error = %q, want diagnostic document context", err)
	}
	var typeErr *json.UnmarshalTypeError
	if !errors.As(err, &typeErr) {
		t.Errorf("errors.As(%v, *json.UnmarshalTypeError) = false, want wrapped type error", err)
	}
}

func TestParseDCGMDiagnosticOutputFixtures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		wantResult    string
		wantRetryable bool
		wantMessage   string
	}{
		{
			name:          "dcgmi_bad_json.tst",
			wantResult:    "FAIL",
			wantRetryable: true,
			wantMessage:   "JSON Decode error: Expecting value: line 1 column 7 (char 6)",
		},
		{name: "dcgmi_eud_skip.tst", wantResult: "PASS", wantRetryable: true, wantMessage: "Diags done"},
		{
			name:          "dcgmi_memtest_fail.tst",
			wantResult:    "FAIL",
			wantRetryable: false,
			wantMessage:   "DCGMI failed tests:[TestResult(category='Fake stress', name='Fake memory', status='Fail', entity_group='', entity_id='', info='', warnings='')]",
		},
		{
			name:          "dcgmi_mult_dep_fail.tst",
			wantResult:    "FAIL",
			wantRetryable: false,
			wantMessage:   "DCGMI failed tests:[TestResult(category='Fake deployment', name='Fake page check', status='Fail', entity_group='', entity_id='', info='', warnings=''), TestResult(category='Fake deployment', name='Fake info check', status='Fail', entity_group='', entity_id='', info='', warnings='')]",
		},
		{
			name:          "dcgmi_mult_diag_fail.tst",
			wantResult:    "FAIL",
			wantRetryable: false,
			wantMessage:   "DCGMI failed tests:[TestResult(category='Fake hardware', name='Fake diagnostic', status='Fail', entity_group='GPU', entity_id=0, info='synthetic calculation only', warnings=''), TestResult(category='Fake hardware', name='Fake diagnostic', status='Fail', entity_group='GPU', entity_id=1, info='synthetic calculation only', warnings='')]",
		},
		{
			name:          "dcgmi_mult_diag_warn.tst",
			wantResult:    "FAIL",
			wantRetryable: false,
			wantMessage:   "DCGMI failed tests:[TestResult(category='Fake hardware', name='Fake warning test', status='Fail', entity_group='GPU', entity_id=0, info='', warnings=[{'warning': 'synthetic warning', 'error_severity': 1, 'error_id': 7, 'error_category': 2}])]",
		},
		{name: "dcgmi_mult_run.tst", wantResult: "FAIL", wantRetryable: true, wantMessage: "DCGMI diag already running?"},
		{name: "dcgmi_pass.tst", wantResult: "PASS", wantRetryable: true, wantMessage: "Diags done"},
		{name: "dcgmi_small_json.tst", wantResult: "FAIL", wantRetryable: false, wantMessage: "Ran tests fewer than expected"},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			output, err := dcgmDiagnosticFixtures.ReadFile("testdata/dcgm_diag/" + test.name)
			if err != nil {
				t.Fatalf("ReadFile() error = %v", err)
			}

			assertDCGMParserResult(t, string(output), 4, test.wantResult, test.wantRetryable, test.wantMessage)
		})
	}
}

func TestParseDCGMDiagnosticOutputFailsClosedOnUnsupportedWarningShapes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		output        string
		wantResult    string
		wantRetryable bool
		wantMessage   string
	}{
		{
			name:          "summary extension of non-string warning fails closed",
			output:        `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[{"status":"Pass","warnings":{"warning":"nested"}}],"test_summary":{"status":"Pass","warnings":[{"warning":"summary"}]}}]}]}}`,
			wantResult:    "FAIL",
			wantRetryable: true,
			wantMessage:   "DCGMI diag output unclassifiable",
		},
		{
			name:          "unextended non-string warning is ignored",
			output:        `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[{"status":"Pass","warnings":{"warning":"nested"}}],"test_summary":{"status":"Fail","warnings":[]}}]}]}}`,
			wantResult:    "PASS",
			wantRetryable: true,
			wantMessage:   "Diags done",
		},
		{
			name:          "summary without result warning state fails closed",
			output:        `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[],"test_summary":{"status":"Pass","warnings":[{"warning":"summary"}]}}]}]}}`,
			wantResult:    "FAIL",
			wantRetryable: true,
			wantMessage:   "DCGMI diag output unclassifiable",
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			assertDCGMParserResult(t, test.output, 1, test.wantResult, test.wantRetryable, test.wantMessage)
		})
	}
}

func assertDCGMParserResult(t *testing.T, output string, runLevel int, wantResult string, wantRetryable bool, wantMessage string) {
	t.Helper()
	got := parseDCGMDiagnosticOutput(output, runLevel)
	if got.Result != wantResult || got.Category != "EUD" || got.Retryable != wantRetryable || got.Message != wantMessage {
		t.Errorf("parseDCGMDiagnosticOutput() = %#v, want result %q, category EUD, retryable %t, message %q", got, wantResult, wantRetryable, wantMessage)
	}
}

func TestPythonStringReprPreservesLiteralBackslashesAndUnicode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value string
		want  string
	}{
		{name: "literal escape text", value: `\b`, want: `'\\b'`},
		{name: "printable Unicode", value: "café", want: "'café'"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := pythonStringRepr(test.value); got != test.want {
				t.Errorf("pythonStringRepr(%q) = %q, want %q", test.value, got, test.want)
			}
		})
	}
}

func TestParseDCGMDiagnosticOutputRejectsMisCasedKeys(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		output      string
		wantMessage string
	}{
		{
			name:        "outer diagnostic key",
			output:      `{"dcgm diagnostic":{"test_categories":[{"category":"one","tests":[]},{"category":"two","tests":[]},{"category":"three","tests":[]},{"category":"four","tests":[]}]}}`,
			wantMessage: "DCGMI diag output unavailable",
		},
		{
			name:        "nested test categories key",
			output:      `{"DCGM Diagnostic":{"test_Categories":[{"category":"one","tests":[]},{"category":"two","tests":[]},{"category":"three","tests":[]},{"category":"four","tests":[]}]}}`,
			wantMessage: "DCGMI diag: 'test_categories'",
		},
		{
			name:        "category key",
			output:      `{"DCGM Diagnostic":{"test_categories":[{"Category":"one","tests":[]}]}}`,
			wantMessage: "DCGMI diag output unclassifiable",
		},
		{
			name:        "test key",
			output:      `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"Name":"fake","results":[]}]}]}}`,
			wantMessage: "DCGMI diag output unclassifiable",
		},
		{
			name:        "result key",
			output:      `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[{"Status":"Pass"}]}]}]}}`,
			wantMessage: "DCGMI diag output unclassifiable",
		},
		{
			name:        "summary key",
			output:      `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[],"test_summary":{"Status":"Fail","warnings":[]}}]}]}}`,
			wantMessage: "DCGMI diag output unclassifiable",
		},
		{
			name:        "warning key",
			output:      `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[],"test_summary":{"status":"Fail","warnings":[{"Warning":"summary"}]}}]}]}}`,
			wantMessage: "DCGMI diag output unclassifiable",
		},
		{
			name:        "test summary container key",
			output:      `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[{"status":"Pass"}],"Test_Summary":{"status":"Fail","warnings":[{"warning":"summary"}]}}]}]}}`,
			wantMessage: "DCGMI diag output unclassifiable",
		},
		{
			name:        "summary warnings container key",
			output:      `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[{"status":"Pass"}],"test_summary":{"status":"Fail","Warnings":[{"warning":"summary"}]}}]}]}}`,
			wantMessage: "DCGMI diag output unclassifiable",
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got := parseDCGMDiagnosticOutput(test.output, 1)
			if got.Result != "FAIL" || got.Category != "EUD" || !got.Retryable || got.Message != test.wantMessage {
				t.Errorf("parseDCGMDiagnosticOutput() = %#v, want retryable FAIL/EUD with message %q", got, test.wantMessage)
			}
		})
	}
}

func TestDCGMRawPythonValueRejectsMalformedJSON(t *testing.T) {
	t.Parallel()

	_, err := dcgmRawPythonValue(json.RawMessage(`{`))
	if err == nil {
		t.Fatal("dcgmRawPythonValue() error = nil, want malformed JSON error")
	}
	if !strings.Contains(err.Error(), "decode DCGM JSON value") {
		t.Errorf("dcgmRawPythonValue() error = %q, want contextual decode error", err)
	}
}

func TestDCGMRawPythonValueNormalizesNumbersLikePython(t *testing.T) {
	t.Parallel()

	tests := []struct {
		raw  string
		want string
	}{
		{raw: "1e3", want: "1000.0"},
		{raw: "1e-5", want: "1e-05"},
		{raw: "1e15", want: "1000000000000000.0"},
		{raw: "1e16", want: "1e+16"},
		{raw: "-0", want: "0"},
		{raw: "-0.0", want: "-0.0"},
		{raw: "1.25", want: "1.25"},
		{raw: "1e999", want: "inf"},
		{raw: "-1e999", want: "-inf"},
		{raw: "1e-999", want: "0.0"},
		{raw: "123456789012345678901234567890", want: "123456789012345678901234567890"},
		{raw: `{"value":1e3,"items":[1e-5]}`, want: `{'value': 1000.0, 'items': [1e-05]}`},
	}
	for _, test := range tests {
		test := test
		t.Run(test.raw, func(t *testing.T) {
			t.Parallel()
			got, err := dcgmRawPythonValue(json.RawMessage(test.raw))
			if err != nil {
				t.Fatalf("dcgmRawPythonValue(%q) error = %v", test.raw, err)
			}
			gotRepr, err := dcgmPythonValueRepr(got)
			if err != nil {
				t.Fatalf("dcgmPythonValueRepr(dcgmRawPythonValue(%q)) error = %v", test.raw, err)
			}
			if gotRepr != test.want {
				t.Errorf("dcgmPythonValueRepr(dcgmRawPythonValue(%q)) = %q, want %q", test.raw, gotRepr, test.want)
			}
		})
	}
}

func TestParseDCGMDiagnosticOutputFailsClosedOnUnclassifiableShapes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		output string
	}{
		{
			name:   "categories omit tests",
			output: `{"DCGM Diagnostic":{"test_categories":[{"category":"one"},{"category":"two"},{"category":"three"},{"category":"four"}]}}`,
		},
		{
			name:   "test omits results",
			output: `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake"}]},{"category":"two","tests":[]},{"category":"three","tests":[]},{"category":"four","tests":[]}]}}`,
		},
		{
			name:   "category omits name",
			output: `{"DCGM Diagnostic":{"test_categories":[{"tests":[]},{"category":"two","tests":[]},{"category":"three","tests":[]},{"category":"four","tests":[]}]}}`,
		},
		{
			name:   "test omits name",
			output: `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"results":[]}]},{"category":"two","tests":[]},{"category":"three","tests":[]},{"category":"four","tests":[]}]}}`,
		},
		{
			name:   "results contain null",
			output: `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[null]}]},{"category":"two","tests":[]},{"category":"three","tests":[]},{"category":"four","tests":[]}]}}`,
		},
		{
			name:   "result omits status",
			output: `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[{}]}]},{"category":"two","tests":[]},{"category":"three","tests":[]},{"category":"four","tests":[]}]}}`,
		},
		{
			name:   "summary omits status",
			output: `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[],"test_summary":{"warnings":[]}}]},{"category":"two","tests":[]},{"category":"three","tests":[]},{"category":"four","tests":[]}]}}`,
		},
		{
			name:   "summary warning is null",
			output: `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[],"test_summary":{"status":"Fail","warnings":[null]}}]},{"category":"two","tests":[]},{"category":"three","tests":[]},{"category":"four","tests":[]}]}}`,
		},
		{
			name:   "summary warning omits text",
			output: `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[],"test_summary":{"status":"Fail","warnings":[{}]}}]},{"category":"two","tests":[]},{"category":"three","tests":[]},{"category":"four","tests":[]}]}}`,
		},
		{
			name:   "trailing JSON document",
			output: `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[]},{"category":"two","tests":[]},{"category":"three","tests":[]},{"category":"four","tests":[]}]}} {}`,
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got := parseDCGMDiagnosticOutput(test.output, 4)
			if got.Result != "FAIL" || got.Category != "EUD" || !got.Retryable || got.Message != "DCGMI diag output unclassifiable" {
				t.Errorf("parseDCGMDiagnosticOutput() = %#v, want ordinary retryable EUD failure with unclassifiable message", got)
			}
		})
	}
}
