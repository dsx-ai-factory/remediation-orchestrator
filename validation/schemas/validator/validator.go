// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package validator

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/xeipuuv/gojsonschema"
)

// SchemaLoader loads schema files and their definitions
type SchemaLoader interface {
	LoadSchema(version string) (mainSchema []byte, definitions map[string][]byte, err error)
}

// compiledSchema wraps a compiled gojsonschema.Schema
type compiledSchema struct {
	schema *gojsonschema.Schema
}

// Validator validates JSON data against versioned schemas
type Validator struct {
	schemaLoader SchemaLoader
	cache        map[string]*compiledSchema
	mu           sync.RWMutex
}

// NewValidator creates a validator with the given schema loader
func NewValidator(loader SchemaLoader) *Validator {
	if loader == nil {
		return nil
	}
	return &Validator{
		schemaLoader: loader,
		cache:        make(map[string]*compiledSchema),
	}
}

// Validate validates JSON data against the specified schema version
func (v *Validator) Validate(data []byte, version string) error {
	if len(data) == 0 {
		return fmt.Errorf("data cannot be nil or empty")
	}
	schema, err := v.getOrCompileSchema(version)
	if err != nil {
		return fmt.Errorf("failed to load schema for version %s: %w", version, err)
	}

	documentLoader := gojsonschema.NewBytesLoader(data)
	result, err := schema.schema.Validate(documentLoader)
	if err != nil {
		return fmt.Errorf("validation error: %w", err)
	}

	if !result.Valid() {
		var errs []string
		for _, desc := range result.Errors() {
			errs = append(errs, desc.String())
		}
		return fmt.Errorf("schema validation failed:\n  - %s",
			strings.Join(errs, "\n  - "))
	}

	return nil
}

// SchemaError represents one place a document does not match its schema.
type SchemaError struct {
	// Type is the validator's name for the rule that failed, such as required,
	// invalid_type, or enum.
	Type string
	// Path is a JSON pointer (RFC 6901) to the value that failed. For a missing required
	// member it points at where that member belongs.
	Path    string
	Message string
}

// SchemaErrors reports every place data does not match the schema for version. It returns
// an error only when no schema could be applied, because the version has none or data is
// not JSON; a document that matches returns no SchemaErrors.
func (v *Validator) SchemaErrors(data []byte, version string) ([]SchemaError, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("data cannot be nil or empty")
	}
	schema, err := v.getOrCompileSchema(version)
	if err != nil {
		return nil, fmt.Errorf("failed to load schema for version %s: %w", version, err)
	}
	result, err := schema.schema.Validate(gojsonschema.NewBytesLoader(data))
	if err != nil {
		return nil, fmt.Errorf("validation error: %w", err)
	}

	var errs []SchemaError
	for _, e := range result.Errors() {
		path := jsonPointer(e.Context())
		if property, ok := e.Details()["property"].(string); ok && e.Type() == "required" {
			path += "/" + escapePointerToken(property)
		}
		errs = append(errs, SchemaError{Type: e.Type(), Path: path, Message: e.Description()})
	}
	return errs, nil
}

// contextSeparator splits a validator context into its segments. A JSON key can hold any
// character, so this picks one that a key almost never does.
const contextSeparator = "\x00"

// jsonPointer turns a validator context such as (root).results.0 into /results/0.
func jsonPointer(context *gojsonschema.JsonContext) string {
	var b strings.Builder
	// The first segment is the validator's name for the document root.
	for _, segment := range strings.Split(context.String(contextSeparator), contextSeparator)[1:] {
		b.WriteString("/")
		b.WriteString(escapePointerToken(segment))
	}
	return b.String()
}

// escapePointerToken escapes a key for a JSON pointer: ~ becomes ~0 and / becomes ~1.
func escapePointerToken(token string) string {
	return strings.ReplaceAll(strings.ReplaceAll(token, "~", "~0"), "/", "~1")
}

// getOrCompileSchema gets cached schema or compiles it
func (v *Validator) getOrCompileSchema(version string) (*compiledSchema, error) {
	// Try read lock first
	v.mu.RLock()
	schema, exists := v.cache[version]
	v.mu.RUnlock()
	if exists {
		return schema, nil
	}

	// Acquire write lock to compile
	v.mu.Lock()
	defer v.mu.Unlock()

	// Double-check after acquiring write lock
	if schema, exists := v.cache[version]; exists {
		return schema, nil
	}

	// Load and compile schema
	mainSchemaData, definitions, err := v.schemaLoader.LoadSchema(version)
	if err != nil {
		return nil, err
	}

	compiled, err := compileSchemaWithDefinitions(mainSchemaData, definitions)
	if err != nil {
		return nil, err
	}

	v.cache[version] = compiled
	return compiled, nil
}

// compileSchemaWithDefinitions compiles a schema. All embedded schemas are single-document (1.0.x single file, 2.0.0 bundle); mainSchemaData is used as-is with no mutation.
func compileSchemaWithDefinitions(mainSchemaData []byte, definitions map[string][]byte) (*compiledSchema, error) {
	if len(mainSchemaData) == 0 {
		return nil, fmt.Errorf("mainSchemaData cannot be nil or empty")
	}
	var schemaObj map[string]interface{}
	if err := json.Unmarshal(mainSchemaData, &schemaObj); err != nil {
		return nil, fmt.Errorf("failed to parse main schema: %w", err)
	}
	if len(definitions) != 0 {
		return nil, fmt.Errorf("definitions must be nil or empty; use bundled schema for multi-file versions")
	}
	schema, err := gojsonschema.NewSchema(gojsonschema.NewGoLoader(schemaObj))
	if err != nil {
		return nil, fmt.Errorf("failed to compile schema: %w", err)
	}
	return &compiledSchema{schema: schema}, nil
}
