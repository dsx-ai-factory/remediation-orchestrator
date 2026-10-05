// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/xeipuuv/gojsonschema"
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

	documentLoader := gojsonschema.NewReferenceLoader("file://" + absJsonPath)

	// Validate
	result, err := schema.Validate(documentLoader)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Validation error: %v\n", err)
		os.Exit(1)
	}

	// Check result
	if result.Valid() {
		fmt.Printf("✅ %s is valid\n", filepath.Base(jsonPath))
		os.Exit(0)
	}

	// Report errors
	fmt.Printf("❌ %s is invalid:\n", filepath.Base(jsonPath))
	for _, desc := range result.Errors() {
		fmt.Printf("  - %s\n", desc)
	}
	os.Exit(1)
}

// loadSchema compiles the schema at absSchemaPath. When the main schema has $id and a definitions/
// directory exists, pre-registers definition URLs so they resolve from local files (best practice:
// keep $id for canonical identification; see https://json-schema.org/draft-07/json-schema-release-notes.html).
func loadSchema(absSchemaPath string) (*gojsonschema.Schema, error) {
	mainData, err := os.ReadFile(absSchemaPath)
	if err != nil {
		return nil, err
	}

	var mainObj map[string]interface{}
	if err := json.Unmarshal(mainData, &mainObj); err != nil {
		return nil, err
	}

	baseID, _ := mainObj["$id"].(string)
	schemaDir := filepath.Dir(absSchemaPath)
	defsDir := filepath.Join(schemaDir, "definitions")

	// No $id: load main schema by file URI (relative refs resolve from file).
	if baseID == "" {
		return gojsonschema.NewSchema(gojsonschema.NewReferenceLoader("file://" + absSchemaPath))
	}
	// No definitions dir: same as above.
	info, statErr := os.Stat(defsDir)
	if statErr != nil || !info.IsDir() {
		return gojsonschema.NewSchema(gojsonschema.NewReferenceLoader("file://" + absSchemaPath))
	}

	sl := gojsonschema.NewSchemaLoader()
	// Definition URLs must match $refs in the schema (e.g. .../2.0.0/definitions/foo.json).
	defsBase := strings.TrimSuffix(baseID, "/") + "/"
	entries, _ := os.ReadDir(defsDir)
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		defPath := filepath.Join(defsDir, e.Name())
		url := defsBase + "definitions/" + e.Name()
		if err := sl.AddSchema(url, gojsonschema.NewReferenceLoader("file://"+defPath)); err != nil {
			return nil, fmt.Errorf("add definition %s: %w", e.Name(), err)
		}
	}
	return sl.Compile(gojsonschema.NewReferenceLoader("file://" + absSchemaPath))
}
