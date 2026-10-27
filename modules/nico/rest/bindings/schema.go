// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package bindings

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/rest/gen"
)

// Schema retains OpenAPI constraints so constructors can reject invalid inputs
// before scheduling an activity.
type Schema struct {
	Ref         string             `json:"ref"`
	Kind        string             `json:"kind"`
	Description string             `json:"description"`
	Nullable    bool               `json:"nullable"`
	Properties  map[string]*Schema `json:"properties"`
	Required    []string           `json:"required"`
	Items       *Schema            `json:"items"`
	Additional  *Schema            `json:"additional"`
	Open        bool               `json:"open"`
	OneOf       []*Schema          `json:"oneOf"`
	AnyOf       []*Schema          `json:"anyOf"`
	AllOf       []*Schema          `json:"allOf"`
	Enum        []any              `json:"enum"`
	Minimum     *float64           `json:"minimum"`
	Maximum     *float64           `json:"maximum"`
	MinItems    *int               `json:"minItems"`
	MaxItems    *int               `json:"maxItems"`
	MinLength   *int               `json:"minLength"`
	MaxLength   *int               `json:"maxLength"`
}

// Parameter keeps HTTP placement separate from request types so serialization
// preserves the native API contract.
type Parameter struct {
	Name    string `json:"name"`
	In      string `json:"in"`
	Explode bool   `json:"explode"`
}

// Operation ties request types to HTTP routes and status-specific schemas so
// each response can be decoded according to the API contract.
type Operation struct {
	Name        string             `json:"name"`
	Method      string             `json:"method"`
	Path        string             `json:"path"`
	Description string             `json:"description"`
	Request     string             `json:"request"`
	Response    string             `json:"response"`
	Parameters  []Parameter        `json:"parameters"`
	Responses   map[string]*Schema `json:"responses"`
	Paginated   bool               `json:"paginated"`
}

// Catalog keeps validation and documentation tied to the same pinned schema
// as the generated types.
type Catalog struct {
	Version      string             `json:"version"`
	SourceSHA256 string             `json:"source_sha256"`
	Schemas      map[string]*Schema `json:"schemas"`
	Operations   []Operation        `json:"operations"`
}

// NewCatalog uses the embedded catalog so workers need no external schema file
// or NICo connection at startup.
func NewCatalog() (*Catalog, error) {
	var c Catalog
	if err := json.Unmarshal(gen.Catalog(), &c); err != nil {
		return nil, fmt.Errorf("nico.rest: decode generated catalog: %w", err)
	}

	return &c, nil
}

// ValidateRequest rejects mismatched types and invalid field values before
// a request is scheduled as an activity.
func (c *Catalog) ValidateRequest(op Operation, request Record) error {
	if request.RESTType() != op.Request {
		return fmt.Errorf("nico.rest.%s: request must be %s, got %s", op.Name, op.Request, request.RESTType())
	}

	return c.validate(c.Schemas[request.RESTType()], request.RESTFields())
}

func (c *Catalog) deref(s *Schema) *Schema {
	if s != nil && s.Ref != "" {
		return c.Schemas[s.Ref]
	}
	return s
}

func (c *Catalog) fields(s *Schema) map[string]*Schema {
	result := map[string]*Schema{}
	var visit func(*Schema)
	seen := map[*Schema]bool{}
	visit = func(s *Schema) {
		s = c.deref(s)
		if s == nil || seen[s] {
			return
		}
		seen[s] = true

		for _, k := range workflow.DeterministicKeys(s.Properties) {
			result[k] = s.Properties[k]
		}
		for _, group := range [][]*Schema{s.AllOf, s.OneOf, s.AnyOf} {
			for _, a := range group {
				visit(a)
			}
		}
	}

	visit(s)

	return result
}

func (c *Catalog) required(s *Schema) []string {
	s = c.deref(s)
	if s == nil {
		return nil
	}

	fields := slices.Clone(s.Required)
	for _, part := range s.AllOf {
		fields = append(fields, c.required(part)...)
	}

	return fields
}

// validate checks request shape without trying to reproduce server-side resource
// validation. Response records retain fields even when newer servers add them.
func (c *Catalog) validate(s *Schema, value any) error {
	if s == nil {
		return nil
	}
	if s.Ref != "" {
		if value == nil && s.Nullable {
			return nil
		}
		return c.validate(c.Schemas[s.Ref], value)
	}
	if value == nil {
		return c.validateNull(s)
	}

	if err := c.validateCompositions(s, value); err != nil {
		return err
	}
	if err := validateEnum(s, value); err != nil {
		return err
	}

	switch s.Kind {
	case "object", "":
		return c.validateObject(s, value)
	case "array":
		return c.validateArray(s, value)
	case "string":
		return validateString(s, value)
	case "boolean":
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("expected a bool")
		}
	case "integer", "number":
		return validateNumber(s, value)
	case "null":
		return fmt.Errorf("expected None")
	}

	return nil
}

func (c *Catalog) validateNull(s *Schema) error {
	if s.Nullable || s.Kind == "null" || s.Kind == "" && len(s.OneOf)+len(s.AnyOf)+len(s.AllOf) == 0 {
		return nil
	}

	for _, a := range append(slices.Clone(s.OneOf), s.AnyOf...) {
		if c.validate(a, nil) == nil {
			return nil
		}
	}

	return fmt.Errorf("null is not allowed")
}

func (c *Catalog) validateCompositions(s *Schema, value any) error {
	for _, group := range [][]*Schema{s.OneOf, s.AnyOf} {
		if len(group) == 0 {
			continue
		}

		matches := 0
		for _, alternative := range group {
			if c.validate(alternative, value) == nil {
				matches++
			}
		}
		if matches == 0 {
			return fmt.Errorf("value does not match any allowed alternative")
		}
		if len(s.OneOf) > 0 && matches != 1 {
			return fmt.Errorf("value must match exactly one allowed alternative")
		}
	}

	for _, a := range s.AllOf {
		if err := c.validate(a, value); err != nil {
			return err
		}
	}

	return nil
}

func (c *Catalog) validateObject(s *Schema, value any) error {
	if s.Kind == "" && len(s.Properties) == 0 && len(s.Required) == 0 {
		return nil
	}

	fields, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("expected an object")
	}

	for _, name := range s.Required {
		if _, ok := fields[name]; !ok {
			return fmt.Errorf("missing required field %q", name)
		}
	}

	for _, name := range workflow.DeterministicKeys(fields) {
		field, known := s.Properties[name]
		if !known {
			field = s.Additional
		}
		if field != nil {
			if err := c.validate(field, fields[name]); err != nil {
				return fmt.Errorf("field %q: %w", name, err)
			}
		}
	}

	return nil
}

func (c *Catalog) validateArray(s *Schema, value any) error {
	values, ok := value.([]any)
	if !ok {
		return fmt.Errorf("expected a list")
	}

	if s.MinItems != nil && len(values) < *s.MinItems || s.MaxItems != nil && len(values) > *s.MaxItems {
		return fmt.Errorf("list length is outside the allowed range")
	}

	for i, v := range values {
		if err := c.validate(s.Items, v); err != nil {
			return fmt.Errorf("item %d: %w", i, err)
		}
	}

	return nil
}

func (c *Catalog) typeName(s *Schema) string {
	if s == nil {
		return "any"
	}
	if s.Ref != "" {
		if gen.HasType(s.Ref) {
			return "nico.rest." + s.Ref
		}
		return c.typeName(c.Schemas[s.Ref])
	}

	kind := s.Kind
	switch kind {
	case "integer":
		kind = "int"
	case "number":
		kind = "float"
	case "boolean":
		kind = "bool"
	case "null":
		kind = "None"
	case "array":
		kind = "list[" + c.typeName(s.Items) + "]"
	case "object":
		kind = "dict[string:" + c.typeName(s.Additional) + "]"
	case "":
		kind = "any"
	}

	choices := []string{}

	for _, a := range append(slices.Clone(s.OneOf), s.AnyOf...) {
		choices = append(choices, c.typeName(a))
	}
	if len(choices) > 0 {
		kind = strings.Join(choices, " | ")
	}
	if s.Nullable {
		kind += " | None"
	}

	return kind
}

func validateEnum(s *Schema, value any) error {
	if len(s.Enum) == 0 {
		return nil
	}

	for _, choice := range s.Enum {
		if fmt.Sprint(choice) == fmt.Sprint(value) {
			return nil
		}
	}

	return fmt.Errorf("expected one of %v", s.Enum)
}

func validateString(s *Schema, value any) error {
	v, ok := value.(string)
	if !ok {
		return fmt.Errorf("expected a string")
	}

	if s.MinLength != nil && utf8.RuneCountInString(v) < *s.MinLength || s.MaxLength != nil && utf8.RuneCountInString(v) > *s.MaxLength {
		return fmt.Errorf("string length is outside the allowed range")
	}

	return nil
}

func validateNumber(s *Schema, value any) error {
	switch value.(type) {
	case json.Number, float64, float32, int, int32, int64, uint, uint32, uint64:
	default:
		return fmt.Errorf("expected a number")
	}

	number, err := json.Marshal(value)
	if err != nil {
		return err
	}

	var n json.Number
	if decodeErr := json.Unmarshal(number, &n); decodeErr != nil {
		return fmt.Errorf("expected a number")
	}

	v, err := n.Float64()
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return fmt.Errorf("expected a finite number")
	}
	if s.Kind == "integer" && math.Trunc(v) != v {
		return fmt.Errorf("expected an integer")
	}
	if s.Minimum != nil && v < *s.Minimum || s.Maximum != nil && v > *s.Maximum {
		return fmt.Errorf("number is outside the allowed range")
	}

	return nil
}
