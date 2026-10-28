// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"golang.org/x/mod/semver"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser/v1"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser/v2"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser/v3"
	"github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/validator"
)

// ErrUnsupportedVersion is returned when the schema version is not supported by any available parser.
var ErrUnsupportedVersion = errors.New("unsupported schema version")

// ErrMissingSchemaVersion is returned when JSON data has no top-level schema_version key.
// Callers scanning a directory of mixed JSON can use errors.Is to skip non-result files.
var ErrMissingSchemaVersion = errors.New("missing schema_version")

var (
	globalValidator *validator.Validator
	validatorMu     sync.Mutex
)

// getValidator returns singleton validator instance
func getValidator() *validator.Validator {
	validatorMu.Lock()
	defer validatorMu.Unlock()

	if globalValidator != nil {
		return globalValidator
	}

	globalValidator = validator.NewValidator(validator.NewEmbeddedSchemaLoader())
	return globalValidator
}

// detectSchemaVersion extracts the schema_version field from JSON data
// using a streaming decoder that stops after finding the field. This avoids loading
// large result files entirely into memory just to check the version.
// Returns ErrMissingSchemaVersion if the field is absent.
func detectSchemaVersion(data []byte) (string, error) {
	if len(data) == 0 {
		return "", fmt.Errorf("data cannot be empty")
	}

	decoder := json.NewDecoder(bytes.NewReader(data))

	// Read the opening brace
	token, err := decoder.Token()
	if err != nil {
		return "", fmt.Errorf("invalid JSON: %w", err)
	}
	if delim, ok := token.(json.Delim); !ok || delim != '{' {
		return "", fmt.Errorf("expected JSON object, got %v", token)
	}

	// Stream through top-level fields looking for schema_version
	for decoder.More() {
		// Read field name
		token, err := decoder.Token()
		if err != nil {
			return "", fmt.Errorf("error reading JSON: %w", err)
		}

		fieldName, ok := token.(string)
		if !ok {
			return "", fmt.Errorf("expected field name, got %v", token)
		}

		if fieldName == "schema_version" {
			// Read the value
			token, err := decoder.Token()
			if err != nil {
				return "", fmt.Errorf("error reading schema_version: %w", err)
			}

			version, ok := token.(string)
			if !ok {
				return "", fmt.Errorf("schema_version must be a string, got %v", token)
			}

			// Validate that version is a valid semantic version
			// The semver package requires a "v" prefix for validation
			if !semver.IsValid("v" + version) {
				return "", fmt.Errorf("schema_version must be a valid semantic version (e.g., \"1.0.0\"), got %q", version)
			}

			return version, nil
		}

		// Skip this field's value
		var discard any
		if err := decoder.Decode(&discard); err != nil {
			return "", fmt.Errorf("error skipping field %s: %w", fieldName, err)
		}
	}

	return "", ErrMissingSchemaVersion
}

// getParserForVersion returns the appropriate parser for a given schema version.
// Returns an error if the schema version is not supported.
func getParserForVersion(version string) (parser.Parser, error) {
	if version == "" {
		return nil, fmt.Errorf("version cannot be empty")
	}

	// All 1.0.x versions use the v1 parser
	if strings.HasPrefix(version, "1.0.") {
		return v1.NewParser(), nil
	}

	// All 2.x versions use the v2 parser
	if strings.HasPrefix(version, "2.") {
		return v2.NewParser(), nil
	}

	if strings.HasPrefix(version, "3.") {
		return v3.NewParser(), nil
	}

	// Return error for any other version
	return nil, fmt.Errorf("%w: %s", ErrUnsupportedVersion, version)
}

// Parse detects the schema version and parses the results using the appropriate parser.
// On failure, *ParseError is returned with the stage at which parsing failed.
func Parse(ctx context.Context, data []byte, runID string) (*parser.ParsedResult, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("data cannot be empty")
	}
	if runID == "" {
		return nil, fmt.Errorf("runID cannot be empty")
	}

	version, err := detectSchemaVersion(data)
	if err != nil {
		return nil, &ParseError{SchemaVersion: "unknown", Stage: StageVersionDetection, Err: fmt.Errorf("failed to detect schema version: %w", err)}
	}

	// Validate against schema BEFORE parsing
	v := getValidator()

	if validationErr := v.Validate(data, version); validationErr != nil {
		return nil, &ParseError{SchemaVersion: version, Stage: StageSchemaValidation, Err: fmt.Errorf("schema validation failed for version %s: %w", version, validationErr)}
	}

	p, err := getParserForVersion(version)
	if err != nil {
		return nil, &ParseError{SchemaVersion: version, Stage: StageParsing, Err: err}
	}

	result, err := p.Parse(ctx, data, runID)
	if err != nil {
		return nil, &ParseError{SchemaVersion: version, Stage: StageParsing, Err: err}
	}

	return result, nil
}
