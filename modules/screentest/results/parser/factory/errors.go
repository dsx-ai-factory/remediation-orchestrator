// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import "fmt"

// Stage constants for ParseError.Stage.
const (
	StageVersionDetection = "version_detection"
	StageSchemaValidation = "schema_validation"
	StageParsing          = "parsing"
)

// ParseError is returned by Parse for parsing-pipeline failures. It carries the schema
// version detected before the failure and the stage at which parsing failed, making
// failure context available to callers for metrics, logging, and alerting.
// Stage is one of StageVersionDetection, StageSchemaValidation, or StageParsing.
type ParseError struct {
	SchemaVersion string
	Stage         string
	Err           error
}

func (e *ParseError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("parse error at stage %q", e.Stage)
	}
	return fmt.Sprintf("parse error at stage %q: %v", e.Stage, e.Err)
}

func (e *ParseError) Unwrap() error { return e.Err }
