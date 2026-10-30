// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
	errs, err := v.SchemaErrors(data, version)
	if err != nil {
		return err
	}
	return SchemaFailure(errs)
}

// SchemaFailure returns nil when errs is empty. Otherwise it returns an error that
// lists each SchemaError, starting with "schema validation failed:".
func SchemaFailure(errs []SchemaError) error {
	if len(errs) == 0 {
		return nil
	}
	resultErrorMessages := make([]string, len(errs))
	for i, schemaErr := range errs {
		resultErrorMessages[i] = schemaErr.resultErrorMessage
	}
	return fmt.Errorf("schema validation failed:\n  - %s", strings.Join(resultErrorMessages, "\n  - "))
}

// SchemaError represents one place a document does not match its schema.
type SchemaError struct {
	// Type is the validator's name for the rule that failed, such as required,
	// invalid_type, or enum.
	Type string
	// Path is a JSON pointer (RFC 6901) to the value that failed. For a missing required
	// member it points at where that member belongs.
	Path               string
	Message            string
	resultErrorMessage string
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
	return schemaErrors(schema, data)
}

// DefinitionErrors reports every place data does not match one definition in the schema
// for version, such as "target", for a value that stands alone rather than inside a
// whole document. It returns an error when the version has no schema, the schema has no
// such definition, or data is not JSON.
func (v *Validator) DefinitionErrors(data []byte, version, definition string) ([]SchemaError, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("data cannot be nil or empty")
	}
	schema, err := v.getOrCompileDefinition(version, definition)
	if err != nil {
		return nil, fmt.Errorf("failed to load definition %q for version %s: %w", definition, version, err)
	}
	return schemaErrors(schema, data)
}

func schemaErrors(schema *compiledSchema, data []byte) ([]SchemaError, error) {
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
		errs = append(errs, SchemaError{Type: e.Type(), Path: path, Message: e.Description(), resultErrorMessage: e.String()})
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

// getOrCompileDefinition gets the cached schema for one definition of a version's
// schema, or compiles it: the version's definitions, with the root pointing at the one
// asked for.
func (v *Validator) getOrCompileDefinition(version, definition string) (*compiledSchema, error) {
	key := version + "#/definitions/" + definition
	v.mu.RLock()
	schema, exists := v.cache[key]
	v.mu.RUnlock()
	if exists {
		return schema, nil
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	if schema, exists = v.cache[key]; exists {
		return schema, nil
	}

	mainSchemaData, _, err := v.schemaLoader.LoadSchema(version)
	if err != nil {
		return nil, err
	}
	var schemaObj map[string]any
	if err = json.Unmarshal(mainSchemaData, &schemaObj); err != nil {
		return nil, fmt.Errorf("failed to parse main schema: %w", err)
	}
	definitions, _ := schemaObj["definitions"].(map[string]any)
	if _, ok := definitions[definition]; !ok {
		return nil, fmt.Errorf("the schema has no definition %q", definition)
	}
	compiled, err := gojsonschema.NewSchema(gojsonschema.NewGoLoader(map[string]any{
		"definitions": definitions,
		"$ref":        "#/definitions/" + definition,
	}))
	if err != nil {
		return nil, fmt.Errorf("failed to compile definition: %w", err)
	}
	schema = &compiledSchema{schema: compiled}
	v.cache[key] = schema
	return schema, nil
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
