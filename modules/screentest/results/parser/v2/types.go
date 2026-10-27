// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package v2 implements the 2.0.0 screen test results parser.
// Canonical types live in validation/schemas/2.0.0; these aliases preserve API compatibility.
package v2

import (
	v200 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/2.0.0"
)

const (
	SchemaVersion200 = v200.SchemaVersion200
	SchemaVersion210 = v200.SchemaVersion210
	StatusPass       = v200.StatusPass
	StatusFail       = v200.StatusFail
	StatusError      = v200.StatusError
	StatusTimeout    = v200.StatusTimeout
	StatusSkipped    = v200.StatusSkipped
	StatusAborted    = v200.StatusAborted
)

type (
	RawResult        = v200.RawResult
	ResultSummary    = v200.ResultSummary
	ExecutionSummary = v200.ExecutionSummary
	Environment      = v200.Environment
	Host             = v200.Host
	Results          = v200.Results
	TestResult       = v200.TestResult
	PerHostResult    = v200.PerHostResult
)

// rawArtifact represents a single entry in the top-level artifacts array.
// v2 artifacts are run-level (not per-test); locations may be filesystem
// paths or S3 URIs depending on the test runner version.
type rawArtifact struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Location string `json:"location"`
	Type     string `json:"type,omitempty"`
}

// Unexported aliases for extractor and tests.
type (
	testError       = v200.TestError
	rawMetric       = v200.RawMetric
	rawPassCriteria = v200.RawPassCriteria
)
