// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validator

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// SchemaLoader loads schema files and their definitions
type SchemaLoader interface {
	LoadSchema(version string) (mainSchema []byte, definitions map[string][]byte, err error)
}

// compiledSchema wraps a compiled jsonschema.Schema
type compiledSchema struct {
	schema *jsonschema.Schema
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
	instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("validation error: %w", err)
	}

	err = schema.schema.Validate(instance)
	if err == nil {
		return nil, nil
	}
	var validationErr *jsonschema.ValidationError
	if !errors.As(err, &validationErr) {
		return nil, fmt.Errorf("validation error: %w", err)
	}
	var errs []SchemaError
	collectSchemaErrors(validationErr, message.NewPrinter(language.English), &errs)
	// Object members are visited in map order, so sort violations for stable output.
	slices.SortStableFunc(errs, func(a, b SchemaError) int {
		return cmp.Or(comparePaths(a.Path, b.Path), strings.Compare(a.Type, b.Type), strings.Compare(a.Message, b.Message))
	})
	return errs, nil
}

// collectSchemaErrors appends one SchemaError per failed rule. Errors that only group
// their causes are expanded. anyOf and oneOf are kept whole, because their causes
// describe every branch and would bury the one failure the author needs to fix.
func collectSchemaErrors(e *jsonschema.ValidationError, printer *message.Printer, errs *[]SchemaError) {
	switch e.ErrorKind.(type) {
	case *kind.Schema, *kind.Group, *kind.Reference, *kind.AllOf:
		if len(e.Causes) > 0 {
			for _, cause := range e.Causes {
				collectSchemaErrors(cause, printer, errs)
			}
			return
		}
	case *kind.AdditionalProperties:
		// jsonschema emits these in map-iteration order, and they end up in the
		// LocalizedString() output for this error type.  Sort them for determinism / comparision purposes.
		slices.Sort(e.ErrorKind.(*kind.AdditionalProperties).Properties)
	}

	location := locationLabel(e.InstanceLocation)
	if required, ok := e.ErrorKind.(*kind.Required); ok {
		// A missing member is reported where it belongs, so each path addresses the
		// value it names.
		for _, missing := range required.Missing {
			msg := missing + " is required"
			*errs = append(*errs, SchemaError{
				Type:               "required",
				Path:               jsonPointer(e.InstanceLocation) + "/" + escapePointerToken(missing),
				Message:            msg,
				resultErrorMessage: location + ": " + msg,
			})
		}
		return
	}
	msg := e.ErrorKind.LocalizedString(printer)
	*errs = append(*errs, SchemaError{
		Type:               errorTypeStringFromKind(e.ErrorKind),
		Path:               jsonPointer(e.InstanceLocation),
		Message:            msg,
		resultErrorMessage: location + ": " + msg,
	})
}

func errorTypeStringFromKind(k jsonschema.ErrorKind) string {
	switch k.(type) {
	case *kind.Type:
		return "invalid_type"
	case *kind.AdditionalProperties:
		return "additional_property_not_allowed"
	case *kind.UniqueItems:
		return "unique"
	case *kind.Enum:
		return "enum"
	case *kind.Required:
		return "required"
	}
	path := k.KeywordPath()
	if len(path) == 0 {
		return "invalid"
	}
	return camelToSnakeCase(path[0])
}

func camelToSnakeCase(keyword string) string {
	var b strings.Builder
	for i, r := range keyword {
		if unicode.IsUpper(r) {
			if i > 0 {
				b.WriteByte('_')
			}
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

func locationLabel(location []string) string {
	if len(location) == 0 {
		return "(root)"
	}
	return strings.Join(location, ".")
}

// jsonPointer turns an instance location such as [results 0] into /results/0.
func jsonPointer(location []string) string {
	var b strings.Builder
	for _, segment := range location {
		b.WriteString("/")
		b.WriteString(escapePointerToken(segment))
	}
	return b.String()
}

// escapePointerToken escapes a key for a JSON pointer: ~ becomes ~0 and / becomes ~1.
func escapePointerToken(token string) string {
	return strings.ReplaceAll(strings.ReplaceAll(token, "~", "~0"), "/", "~1")
}

// comparePaths orders JSON pointer paths naturally so array indices compare
// numerically: /results/2 sorts before /results/10, not after it. Numeric segments
// sort before non-numeric ones so the order stays transitive. Non-numeric segments
// and unmatched tails compare lexicographically.
func comparePaths(a, b string) int {
	as, bs := strings.Split(a, "/"), strings.Split(b, "/")
	for i := 1; i < len(as) && i < len(bs); i++ {
		if c := compareSegments(as[i], bs[i]); c != 0 {
			return c
		}
	}
	return strings.Compare(a, b)
}

func compareSegments(a, b string) int {
	an, aerr := strconv.ParseUint(a, 10, 64)
	bn, berr := strconv.ParseUint(b, 10, 64)
	switch {
	case aerr == nil && berr == nil:
		return cmp.Or(cmp.Compare(an, bn), strings.Compare(a, b))
	case aerr == nil:
		return -1
	case berr == nil:
		return 1
	}
	return strings.Compare(a, b)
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
	schemaObj, err := parseSchema(mainSchemaData)
	if err != nil {
		return nil, err
	}
	definitions, _ := schemaObj["definitions"].(map[string]any)
	if _, ok := definitions[definition]; !ok {
		return nil, fmt.Errorf("the schema has no definition %q", definition)
	}
	compiled, err := compile(map[string]any{
		"definitions": definitions,
		"$ref":        "#/definitions/" + definition,
	})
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
	schemaObj, err := parseSchema(mainSchemaData)
	if err != nil {
		return nil, err
	}
	if len(definitions) != 0 {
		return nil, fmt.Errorf("definitions must be nil or empty; use bundled schema for multi-file versions")
	}
	schema, err := compile(schemaObj)
	if err != nil {
		return nil, fmt.Errorf("failed to compile schema: %w", err)
	}
	return &compiledSchema{schema: schema}, nil
}

// schemaResourceURL names the in-memory schema. It is not a file URL, so a relative
// reference without an $id to anchor it cannot resolve to a path on the local disk; it
// reaches noExternalLoader instead.
const schemaResourceURL = "mem://schema.json"

// noExternalLoader refuses every URL. Validated schemas are self-contained bundles, so a
// reference that leaves the document is a schema bug, and it should fail compilation
// rather than read a file or fetch a URL. Metaschemas are built into the library and
// never reach a loader.
type noExternalLoader struct{}

func (noExternalLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("external schema references are not allowed: %s", url)
}

// parseSchema decodes schema JSON with the library's decoder, which keeps numbers exact.
func parseSchema(data []byte) (map[string]any, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("failed to parse main schema: %w", err)
	}
	obj, ok := doc.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("failed to parse main schema: the schema must be a JSON object")
	}
	return obj, nil
}

// compile compiles a schema document as draft-07 unless it names its own draft, and
// asserts formats such as date-time.
func compile(schemaObj map[string]any) (*jsonschema.Schema, error) {
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft7)
	compiler.AssertFormat()
	compiler.UseLoader(noExternalLoader{})
	if err := compiler.AddResource(schemaResourceURL, schemaObj); err != nil {
		return nil, err
	}
	return compiler.Compile(schemaResourceURL)
}
