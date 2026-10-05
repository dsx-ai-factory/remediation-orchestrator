// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package enroot

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBoundDiagnosticPreservesValidQuotedText(t *testing.T) {
	message := strings.Repeat("x", 100) + `"quoted"` + strings.Repeat("z", maxDiagnosticBytes)
	bounded := boundDiagnostic(message)
	if !utf8.ValidString(bounded) {
		t.Fatalf("boundDiagnostic() returned invalid UTF-8")
	}
	if len(bounded) < maxDiagnosticBytes-4 {
		t.Fatalf("boundDiagnostic() length = %d, want close to %d", len(bounded), maxDiagnosticBytes)
	}
	if !strings.Contains(bounded, `"quoted"`) {
		t.Fatalf("boundDiagnostic() dropped ordinary quoted text")
	}
}

func TestBoundRunResultFitsSerializedLimit(t *testing.T) {
	attempts := make([]Attempt, 5000)
	for index := range attempts {
		attempts[index] = Attempt{
			Number:   uint(index + 1),
			Result:   ResultFail,
			Category: CategoryExecution,
			Message:  strings.Repeat("diagnostic", maxDiagnosticBytes),
		}
	}
	bounded := boundRunResult(RunResult{
		Result:   ResultFail,
		Category: CategoryExecution,
		Message:  strings.Repeat("top-level", maxDiagnosticBytes),
		Attempts: attempts,
	})
	serialized, err := json.Marshal(bounded)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	if len(serialized) > maxSerializedResultBytes {
		t.Fatalf("serialized result size = %d, want at most %d", len(serialized), maxSerializedResultBytes)
	}
}
