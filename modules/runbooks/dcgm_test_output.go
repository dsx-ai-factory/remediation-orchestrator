// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"encoding/json"
	"time"

	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

func marshalDCGMTestOutput(result *DcgmValidationResult) ([]byte, error) {
	if result.StartedAt.IsZero() {
		return json.Marshal(result.Results)
	}
	// Rebuild attempts from consumed fields so producer extensions cannot leak into direct artifacts.
	var attempts []report.Attempt
	if result.Results.Attempts != nil {
		attempts = make([]report.Attempt, len(result.Results.Attempts))
		for i, attempt := range result.Results.Attempts {
			attempts[i] = report.Attempt{Attempt: attempt.Attempt, Result: attempt.Result, Category: attempt.Category, Message: attempt.Message, Retryable: attempt.Retryable}
		}
	}
	type directTestOutput struct {
		Result    string                 `json:"result,omitempty"`
		Category  string                 `json:"category,omitempty"`
		Message   string                 `json:"message,omitempty"`
		TestName  string                 `json:"test_name"`
		ExitCode  int                    `json:"exit_code"`
		Retryable bool                   `json:"retryable"`
		Attempts  []report.Attempt       `json:"attempts,omitempty"`
		Schema    string                 `json:"schema"`
		StartedAt time.Time              `json:"started_at"`
		Evidence  *DCGMExecutionEvidence `json:"execution_evidence,omitempty"`
	}
	return json.Marshal(directTestOutput{
		Result: result.Results.Result, Category: result.Results.Category,
		Message: result.Results.Message, TestName: dcgmTestName, ExitCode: result.Results.ExitCode,
		Retryable: result.Results.Retryable, Attempts: attempts,
		Schema: result.Results.Schema, StartedAt: result.StartedAt, Evidence: result.Evidence,
	})
}
