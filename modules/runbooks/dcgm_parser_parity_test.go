// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import "testing"

type dcgmParserParityCase struct {
	name          string
	output        string
	runLevel      int
	wantResult    string
	wantRetryable bool
	wantMessage   string
}

func dcgmParserParityCases() []dcgmParserParityCase {
	return []dcgmParserParityCase{
		{
			name:          "passing diagnostic",
			output:        `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[{"status":"Pass"}]}]}]}}`,
			runLevel:      1,
			wantResult:    "PASS",
			wantRetryable: true,
			wantMessage:   "Diags done",
		},
		{
			name:          "summary failure without warnings is ignored",
			output:        `{"DCGM Diagnostic":{"test_categories":[{"category":"Hardware","tests":[{"name":"nvbandwidth","results":[{"status":"Pass"}],"test_summary":{"status":"Fail","warnings":[]}}]}]}}`,
			runLevel:      1,
			wantResult:    "PASS",
			wantRetryable: true,
			wantMessage:   "Diags done",
		},
		{
			name:       "summary warning loop appends cumulative failures",
			output:     `{"DCGM Diagnostic":{"test_categories":[{"category":"Hardware","tests":[{"name":"nvbandwidth","results":[{"status":"Pass"}],"test_summary":{"status":"Fail","warnings":[{"warning":"first"},{"warning":"second"}]}}]}]}}`,
			runLevel:   1,
			wantResult: "FAIL",
			wantMessage: "DCGMI failed tests:[TestSummary(category='Hardware', name='nvbandwidth', status='Fail', warnings='Warning 1: first\\n'), " +
				"TestSummary(category='Hardware', name='nvbandwidth', status='Fail', warnings='Warning 1: first\\nWarning 2: second\\n')]",
		},
		{
			name:        "result warning carries into summary",
			output:      `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[{"status":"Pass","warnings":"prefix"}],"test_summary":{"status":"Fail","warnings":[{"warning":"summary"}]}}]}]}}`,
			runLevel:    1,
			wantResult:  "FAIL",
			wantMessage: "DCGMI failed tests:[TestSummary(category='one', name='fake', status='Fail', warnings='prefixWarning 1: summary\\n')]",
		},
		{
			name:        "result warning carries across tests",
			output:      `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"first","results":[{"status":"Pass","warnings":"prefix"}]},{"name":"second","results":[],"test_summary":{"status":"Fail","warnings":[{"warning":"summary"}]}}]}]}}`,
			runLevel:    1,
			wantResult:  "FAIL",
			wantMessage: "DCGMI failed tests:[TestSummary(category='one', name='second', status='Fail', warnings='prefixWarning 1: summary\\n')]",
		},
		{
			name:        "summary warning carries across tests",
			output:      `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"first","results":[{"status":"Pass","warnings":"prefix"}],"test_summary":{"status":"Pass","warnings":[{"warning":"first"}]}},{"name":"second","results":[],"test_summary":{"status":"Fail","warnings":[{"warning":"second"}]}}]}]}}`,
			runLevel:    1,
			wantResult:  "FAIL",
			wantMessage: "DCGMI failed tests:[TestSummary(category='one', name='second', status='Fail', warnings='prefixWarning 1: first\\nWarning 1: second\\n')]",
		},
		{
			name:        "control characters use Python escapes",
			output:      `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"control","results":[{"status":"Fail","entity_group":"\b","entity_id":"\f","info":"\u0007","warnings":"\u000b"}]}]}]}}`,
			runLevel:    1,
			wantResult:  "FAIL",
			wantMessage: `DCGMI failed tests:[TestResult(category='one', name='control', status='Fail', entity_group='\x08', entity_id='\x0c', info='\x07', warnings='\x0b')]`,
		},
		{
			name:        "C1 control characters use Python hex escapes",
			output:      `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"control","results":[{"status":"Fail","info":"\u0080\u009f"}]}]}]}}`,
			runLevel:    1,
			wantResult:  "FAIL",
			wantMessage: `DCGMI failed tests:[TestResult(category='one', name='control', status='Fail', entity_group='', entity_id='', info='\x80\x9f', warnings='')]`,
		},
		{
			name:        "non-printable Latin-1 uses Python hex escapes",
			output:      `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"control","results":[{"status":"Fail","info":"\u00a0\u00ad"}]}]}]}}`,
			runLevel:    1,
			wantResult:  "FAIL",
			wantMessage: `DCGMI failed tests:[TestResult(category='one', name='control', status='Fail', entity_group='', entity_id='', info='\xa0\xad', warnings='')]`,
		},
		{
			name:        "nested values and Python scalars",
			output:      `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[{"status":"Fail","entity_group":true,"entity_id":null,"info":{"value":1e3,"items":[1e-5]},"warnings":false}]}]}]}}`,
			runLevel:    1,
			wantResult:  "FAIL",
			wantMessage: "DCGMI failed tests:[TestResult(category='one', name='fake', status='Fail', entity_group=True, entity_id=None, info={'value': 1000.0, 'items': [1e-05]}, warnings=False)]",
		},
		{
			name:        "duplicate nested object key",
			output:      `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[{"status":"Fail","info":{"a":1,"b":2,"a":3}}]}]}]}}`,
			runLevel:    1,
			wantResult:  "FAIL",
			wantMessage: "DCGMI failed tests:[TestResult(category='one', name='fake', status='Fail', entity_group='', entity_id='', info={'a': 3, 'b': 2}, warnings='')]",
		},
		{
			name:        "escaped equivalent nested object key",
			output:      `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[{"status":"Fail","info":{"outer":{"a":1,"b":2,"\u0061":3}}}]}]}]}}`,
			runLevel:    1,
			wantResult:  "FAIL",
			wantMessage: "DCGMI failed tests:[TestResult(category='one', name='fake', status='Fail', entity_group='', entity_id='', info={'outer': {'a': 3, 'b': 2}}, warnings='')]",
		},
		{
			name:          "preferred explicit null does not fall back",
			output:        `{"DCGM GPU Diagnostic":null,"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[]},{"category":"two","tests":[]},{"category":"three","tests":[]},{"category":"four","tests":[]}]}}`,
			runLevel:      4,
			wantResult:    "FAIL",
			wantRetryable: true,
			wantMessage:   "DCGMI diag output unavailable",
		},
		{
			name:          "exact result status overrides alias",
			output:        `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[{"status":"Pass","Status":"Fail"}]}]}]}}`,
			runLevel:      1,
			wantResult:    "PASS",
			wantRetryable: true,
			wantMessage:   "Diags done",
		},
		{
			name:          "exact test summary container overrides alias",
			output:        `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[{"status":"Pass"}],"test_summary":{"status":"Pass","warnings":[]},"Test_Summary":{"status":"Fail","warnings":[{"warning":"alias"}]}}]}]}}`,
			runLevel:      1,
			wantResult:    "PASS",
			wantRetryable: true,
			wantMessage:   "Diags done",
		},
		{
			name:          "exact summary warnings container overrides alias",
			output:        `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[{"status":"Pass"}],"test_summary":{"status":"Pass","warnings":[],"Warnings":[{"warning":"alias"}]}}]}]}}`,
			runLevel:      1,
			wantResult:    "PASS",
			wantRetryable: true,
			wantMessage:   "Diags done",
		},
	}
}

func TestParseDCGMDiagnosticOutputMatchesExpectedPythonSemantics(t *testing.T) {
	t.Parallel()

	for _, test := range dcgmParserParityCases() {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			assertDCGMParserResult(t, test.output, test.runLevel, test.wantResult, test.wantRetryable, test.wantMessage)
		})
	}
}
