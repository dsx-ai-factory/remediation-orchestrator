// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintf(os.Stderr, "Usage: validate_schema <schema_file> <json_file>\n")
		fmt.Fprintf(os.Stderr, "\nValidates a JSON file against a JSON Schema.\n")
		fmt.Fprintf(os.Stderr, "\nExamples:\n")
		fmt.Fprintf(os.Stderr, "  validate_schema schema.json data.json\n")
		fmt.Fprintf(os.Stderr, "  validate_schema v3.0.0/screen_test_results_schema.json examples/snst/test.json\n")
		os.Exit(1)
	}

	schemaPath := os.Args[1]
	jsonPath := os.Args[2]

	absSchemaPath, err := filepath.Abs(schemaPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error resolving schema path: %v\n", err)
		os.Exit(1)
	}

	absJsonPath, err := filepath.Abs(jsonPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error resolving JSON path: %v\n", err)
		os.Exit(1)
	}

	schema, err := loadSchema(absSchemaPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading schema: %v\n", err)
		os.Exit(1)
	}

	validationErr, err := validateFile(schema, absJsonPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Validation error: %v\n", err)
		os.Exit(1)
	}

	if validationErr == nil {
		fmt.Printf("%s is valid\n", filepath.Base(jsonPath))
		os.Exit(0)
	}

	fmt.Printf("%s is invalid:\n", filepath.Base(jsonPath))
	for _, v := range collectViolations(validationErr, nil, true) {
		fmt.Printf("  - %s: %s\n", v.location, v.message)
	}
	os.Exit(1)
}

// violation is one place a document does not match its schema.
type violation struct {
	location string
	message  string
}

// collectViolations walks to the rules that actually failed. BasicOutput attributes a
// failure reached through $ref to the reference itself and reports "validation failed"
// in place of the mismatch, which hides the reason in every schema built from
// definitions. anyOf and oneOf are kept whole, matching the embedded validator: their
// causes describe every branch and would bury the one failure the author needs to fix.
func collectViolations(e *jsonschema.ValidationError, violations []violation, doSort bool) []violation {
	sort := func() {
		if doSort {
			slices.SortStableFunc(violations, func(a, b violation) int {
				return cmp.Or(comparePaths(a.location, b.location), strings.Compare(a.message, b.message))
			})
		}
	}
	switch e.ErrorKind.(type) {
	case *kind.Schema, *kind.Group, *kind.Reference, *kind.AllOf:
		for _, cause := range e.Causes {
			violations = collectViolations(cause, violations, false)
		}
		if len(e.Causes) > 0 {
			// Object members are visited in map order, so sort violations for stable output.
			sort()
			return violations
		}
	case *kind.AdditionalProperties:
		// The library lists these in map order, and LocalizedString prints them.
		slices.Sort(e.ErrorKind.(*kind.AdditionalProperties).Properties)
	}
	violations = append(violations, violation{
		location: locationLabel(e.InstanceLocation),
		message:  e.ErrorKind.LocalizedString(printer),
	})
	sort()
	return violations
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

var printer = message.NewPrinter(language.English)

// locationLabel renders an instance location such as [results 0] as the JSON pointer
// /results/0, naming the document root rather than printing an empty pointer.
func locationLabel(location []string) string {
	if len(location) == 0 {
		return "(root)"
	}
	var b strings.Builder
	for _, segment := range location {
		b.WriteString("/")
		b.WriteString(strings.ReplaceAll(strings.ReplaceAll(segment, "~", "~0"), "/", "~1"))
	}
	return b.String()
}

// validateFile validates the JSON file at absJsonPath. It returns a non-nil
// *jsonschema.ValidationError when the document does not match, and an error when the
// file cannot be read or is not JSON.
func validateFile(schema *jsonschema.Schema, absJsonPath string) (*jsonschema.ValidationError, error) {
	file, err := os.Open(absJsonPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	instance, err := jsonschema.UnmarshalJSON(file)
	if err != nil {
		return nil, err
	}
	err = schema.Validate(instance)
	var validationErr *jsonschema.ValidationError
	if errors.As(err, &validationErr) {
		return validationErr, nil
	}
	return nil, err
}

// loadSchema compiles the schema at absSchemaPath. When the main schema has $id and a definitions/
// directory exists, pre-registers definition URLs so they resolve from local files (best practice:
// keep $id for canonical identification; see https://json-schema.org/draft-07/json-schema-release-notes.html).
func loadSchema(absSchemaPath string) (*jsonschema.Schema, error) {
	mainObj, err := readJSON(absSchemaPath)
	if err != nil {
		return nil, err
	}

	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft7)
	compiler.AssertFormat()
	if err = compiler.AddResource(fileReference(absSchemaPath), mainObj); err != nil {
		return nil, err
	}

	mainSchema, _ := mainObj.(map[string]any)
	baseID, _ := mainSchema["$id"].(string)
	defsDir := filepath.Join(filepath.Dir(absSchemaPath), "definitions")
	if baseID == "" {
		return compiler.Compile(fileReference(absSchemaPath))
	}
	info, statErr := os.Stat(defsDir)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return nil, statErr
	}
	// Without a definitions dir, relative refs resolve from the schema file.
	if errors.Is(statErr, os.ErrNotExist) || !info.IsDir() {
		return compiler.Compile(fileReference(absSchemaPath))
	}

	// Definition URLs must match $refs in the schema (e.g. .../2.0.0/definitions/foo.json).
	defsBase := strings.TrimSuffix(baseID, "/") + "/"
	entries, err := os.ReadDir(defsDir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		definition, err := readJSON(filepath.Join(defsDir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("read definition %s: %w", e.Name(), err)
		}
		// Always register the retrieval URL so that $ref by filename keeps working.
		// If the definition also declares a distinct $id, register that too.
		retrievalURL := defsBase + "definitions/" + e.Name()
		if err := compiler.AddResource(retrievalURL, definition); err != nil {
			return nil, fmt.Errorf("add definition %s: %w", e.Name(), err)
		}
		definitionSchema, _ := definition.(map[string]any)
		if rawID, ok := definitionSchema["$id"].(string); ok && rawID != "" {
			base, err := url.Parse(retrievalURL)
			if err != nil {
				return nil, fmt.Errorf("parse retrieval URL for definition %s: %w", e.Name(), err)
			}
			ref, err := url.Parse(rawID)
			if err != nil {
				return nil, fmt.Errorf("parse $id %s of definition %s: %w", rawID, e.Name(), err)
			}
			// A relative $id resolves against the retrieval URL, as the library does
			// when it compiles the definition.
			resolved := base.ResolveReference(ref)
			resolved.Fragment = ""
			if id := resolved.String(); id != retrievalURL {
				if err := compiler.AddResource(id, definition); err != nil {
					return nil, fmt.Errorf("add definition %s ($id %s): %w", e.Name(), rawID, err)
				}
			}
		}
	}
	return compiler.Compile(fileReference(absSchemaPath))
}

func readJSON(path string) (any, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return jsonschema.UnmarshalJSON(file)
}

func fileReference(filename string) string {
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(filename)}).String()
}
