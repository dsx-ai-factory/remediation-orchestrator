// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package enroot

import (
	"encoding/json"
	"regexp"
	"time"
	"unicode/utf8"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

const (
	ResultPass = "PASS"
	ResultFail = "FAIL"

	ResultSourceProducer ResultSource = "producer"
	ResultSourceRuntime  ResultSource = "runtime"

	CategorySuccess         = "success"
	CategoryResult          = "result"
	CategoryImageImport     = "image_import"
	CategoryContainerCreate = "container_create"
	CategoryExecution       = "execution"
	CategoryTimeout         = "timeout"
	CategoryTransport       = "transport"

	maxSerializedResultBytes = 1536 * 1024
	maxDiagnosticBytes       = 4096
	maxResultCategoryBytes   = 64
	oversizeResultMessage    = "container result exceeded serialized size limit"
)

// ResultSource identifies whether result fields came from the workload or Enroot itself.
type ResultSource string

var resultCategoryPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// Attempt is one observable execution or transport attempt.
type Attempt struct {
	Number    uint          `json:"number"`
	Group     uint          `json:"group"`
	Execution uint          `json:"execution"`
	Result    string        `json:"result"`
	Source    ResultSource  `json:"source"`
	Category  string        `json:"category,omitempty"`
	Message   string        `json:"message,omitempty"`
	Retryable bool          `json:"retryable"`
	ExitCode  int           `json:"exit_code,omitempty"`
	Duration  time.Duration `json:"duration"`
}

// Attrs exposes an attempt to Starlark without leaking implementation state.
func (a Attempt) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"number":           scriptrt.MakeStarValue("One-based attempt number.", a.Number),
		"group":            scriptrt.MakeStarValue("One-based outer retry group.", a.Group),
		"execution":        scriptrt.MakeStarValue("One-based execution within the group.", a.Execution),
		"result":           scriptrt.MakeStarValue("Attempt result.", a.Result),
		"source":           scriptrt.MakeStarValue("Origin of the attempt result.", string(a.Source)),
		"category":         scriptrt.MakeStarValue("Attempt category.", a.Category),
		"message":          scriptrt.MakeStarValue("Bounded diagnostic message.", a.Message),
		"retryable":        scriptrt.MakeStarValue("Whether policy may retry this result.", a.Retryable),
		"exit_code":        scriptrt.MakeStarValue("Container process exit code.", a.ExitCode),
		"duration_seconds": scriptrt.MakeStarValue("Attempt duration in seconds.", a.Duration.Seconds()),
	}
}

// LogUploadResult reports optional log-upload handling separately from execution.
type LogUploadResult struct {
	Attempted     bool   `json:"attempted"`
	UploadedFiles int    `json:"uploaded_files,omitempty"`
	Message       string `json:"message,omitempty"`
}

// Attrs exposes log-upload status to Starlark.
func (r LogUploadResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"attempted":      scriptrt.MakeStarValue("Whether an upload was requested.", r.Attempted),
		"uploaded_files": scriptrt.MakeStarValue("Number of files reported as uploaded.", r.UploadedFiles),
		"message":        scriptrt.MakeStarValue("Bounded upload diagnostic.", r.Message),
	}
}

// RunResult is the generic result returned by a container execution.
type RunResult struct {
	Result    string          `json:"result"`
	Source    ResultSource    `json:"source"`
	Category  string          `json:"category,omitempty"`
	Message   string          `json:"message,omitempty"`
	Retryable bool            `json:"retryable"`
	ExitCode  int             `json:"exit_code,omitempty"`
	Attempts  []Attempt       `json:"attempts,omitempty"`
	LogUpload LogUploadResult `json:"log_upload"`

	// Keep synthesized outer eligibility from multiplying the producer retry budget.
	executionRetryable bool
}

// Attrs exposes the generic result to Starlark.
func (r *RunResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"result":     scriptrt.MakeStarValue("Overall result.", r.Result),
		"source":     scriptrt.MakeStarValue("Origin of the overall result.", string(r.Source)),
		"category":   scriptrt.MakeStarValue("Overall category.", r.Category),
		"message":    scriptrt.MakeStarValue("Bounded diagnostic message.", r.Message),
		"retryable":  scriptrt.MakeStarValue("Whether the result remains retryable.", r.Retryable),
		"exit_code":  scriptrt.MakeStarValue("Container process exit code.", r.ExitCode),
		"attempts":   scriptrt.MakeStarValue("Execution attempts.", r.Attempts),
		"log_upload": scriptrt.MakeStarValue("Optional log-upload outcome.", r.LogUpload),
	}
}

type resultPayload struct {
	Result    string `json:"result"`
	Category  string `json:"category,omitempty"`
	Message   string `json:"message,omitempty"`
	Retryable bool   `json:"retryable"`
	ExitCode  *int   `json:"exit_code,omitempty"`
}

// Keep caller-defined categories suitable for stable public results and
// bounded-cardinality metric labels without constraining an omitted category.
func validResultCategory(category string) bool {
	return category == "" || len(category) <= maxResultCategoryBytes && resultCategoryPattern.MatchString(category)
}

// Keep the Temporal payload below its transport limit while retaining as much
// attempt context as safely fits.
func boundRunResult(result RunResult) RunResult {
	result.Message = boundDiagnostic(result.Message)
	result.LogUpload.Message = boundDiagnostic(result.LogUpload.Message)
	// Copy attempts so compaction never mutates the caller's result.
	result.Attempts = append([]Attempt(nil), result.Attempts...)
	for index := range result.Attempts {
		result.Attempts[index].Message = boundDiagnostic(result.Attempts[index].Message)
	}
	if runResultFits(result) {
		return result
	}
	// Attempt messages are the first expendable detail because result, category,
	// and duration still preserve the retry history.
	for index := range result.Attempts {
		result.Attempts[index].Message = ""
	}
	if runResultFits(result) {
		return result
	}
	// Replace an oversized top-level result with a public-safe terminal failure
	// while retaining compact attempt summaries when possible.
	compact := RunResult{
		Result:    ResultFail,
		Source:    ResultSourceRuntime,
		Category:  CategoryResult,
		Message:   oversizeResultMessage,
		Retryable: false,
		ExitCode:  result.ExitCode,
		Attempts:  result.Attempts,
		LogUpload: result.LogUpload,
	}
	if len(compact.Attempts) > 0 {
		last := len(compact.Attempts) - 1
		compact.Attempts[last].Result = compact.Result
		compact.Attempts[last].Category = compact.Category
		compact.Attempts[last].Message = ""
		compact.Attempts[last].Retryable = false
	}
	if runResultFits(compact) {
		return compact
	}
	// Pathological attempt counts can exceed the budget even without messages.
	compact.Attempts = nil
	return compact
}

// Measure encoded bytes because Temporal transports serialized payloads, not
// in-memory structs.
func runResultFits(result RunResult) bool {
	serialized, err := json.Marshal(result)
	return err == nil && len(serialized) <= maxSerializedResultBytes
}

// Truncate on a UTF-8 boundary so diagnostics remain serializable after their
// caller-controlled contents are bounded.
func boundDiagnostic(message string) string {
	if len(message) <= maxDiagnosticBytes {
		return message
	}
	bounded := message[:maxDiagnosticBytes]
	for len(bounded) > 0 && !utf8.ValidString(bounded) {
		bounded = bounded[:len(bounded)-1]
	}
	return bounded
}
