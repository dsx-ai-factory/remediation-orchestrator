// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestParseDCGMDiagnosticOutputRejectsInvalidUTF8(t *testing.T) {
	t.Parallel()

	output := bytes.Join([][]byte{
		[]byte(`{"ignored":"`),
		{0xff},
		[]byte(`","DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[{"status":"Pass"}]}]}]}}`),
	}, nil)
	got := parseDCGMDiagnosticOutput(string(output), 1)
	if got.Result != "FAIL" || got.Category != "EUD" || !got.Retryable || got.Message != "DCGMI diag output unclassifiable" {
		t.Errorf("parseDCGMDiagnosticOutput() = %#v, want bounded retryable FAIL/EUD for invalid UTF-8", got)
	}
}

func TestParseDCGMDiagnosticOutputRejectsNonStandardJSONConstants(t *testing.T) {
	t.Parallel()

	for _, constant := range []string{"NaN", "Infinity", "-Infinity"} {
		constant := constant
		t.Run(constant, func(t *testing.T) {
			t.Parallel()
			output := `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[{"status":"Pass","info":` + constant + `}]}]}]}}`
			got := parseDCGMDiagnosticOutput(output, 1)
			if got.Result != "FAIL" || got.Category != "EUD" || !got.Retryable || !strings.HasPrefix(got.Message, "JSON Decode error:") {
				t.Errorf("parseDCGMDiagnosticOutput() = %#v, want retryable FAIL/EUD JSON decode error", got)
			}
		})
	}
}

func TestParseDCGMDiagnosticOutputClassifiesMalformedJSON(t *testing.T) {
	t.Parallel()

	for _, output := range []string{`{foo}`, `{"é": }`} {
		output := output
		t.Run(output, func(t *testing.T) {
			t.Parallel()
			got := parseDCGMDiagnosticOutput(output, 1)
			if got.Result != "FAIL" || got.Category != "EUD" || !got.Retryable || !strings.HasPrefix(got.Message, "JSON Decode error:") {
				t.Errorf("parseDCGMDiagnosticOutput() = %#v, want retryable FAIL/EUD JSON decode error", got)
			}
		})
	}
}

func TestDCGMJSONDecodeMessageFindsWrappedSyntaxError(t *testing.T) {
	t.Parallel()

	output := `{"x": }`
	wrapped := fmt.Errorf("decode envelope: %w", &json.SyntaxError{Offset: 7})
	if got, want := dcgmJSONDecodeMessage(output, wrapped), "JSON Decode error: Expecting value: line 1 column 7 (char 6)"; got != want {
		t.Errorf("dcgmJSONDecodeMessage() = %q, want %q", got, want)
	}
}

func TestParseDCGMDiagnosticOutputDocumentsUnsupportedLoneSurrogate(t *testing.T) {
	t.Parallel()

	output := `{"DCGM Diagnostic":{"test_categories":[{"category":"one","tests":[{"name":"fake","results":[{"status":"Fail","info":"\ud800"}]}]}]}}`
	got := parseDCGMDiagnosticOutput(output, 1)
	if got.Result != "FAIL" || got.Category != "EUD" || got.Retryable || !strings.Contains(got.Message, "info='�'") {
		t.Errorf("parseDCGMDiagnosticOutput() = %#v, want non-retryable FAIL/EUD with Go's replacement rune", got)
	}
}
