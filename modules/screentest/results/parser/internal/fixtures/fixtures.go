// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package fixtures provides test utilities for parser tests.
// This package handles loading test fixtures from Bazel runfiles,
// which is necessary for accessing schema files from //validation/schemas/
// that live outside the parser package.
package fixtures

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bazelbuild/rules_go/go/runfiles"
)

// LoadFixture loads a test fixture file using Bazel runfiles.
// The path should be relative to the workspace root (e.g., "validation/schemas/2.0.0/examples/snst/single_node_pass.json").
//
// This is necessary for accessing files from other Bazel packages that are specified
// as data dependencies in BUILD files.
func LoadFixture(t *testing.T, path string) []byte {
	t.Helper()

	r, err := runfiles.New()
	if err != nil {
		t.Fatalf("Failed to create runfiles: %v", err)
	}

	// Resolve the schema owner through Bazel repository mapping.
	fullPath, err := r.Rlocation("nv_maestro/" + path)
	if err != nil {
		t.Fatalf("Failed to locate %s: %v", path, err)
	}

	data, err := os.ReadFile(fullPath)
	if err != nil {
		t.Fatalf("Failed to read %s: %v", fullPath, err)
	}

	return data
}

// LoadSchemaFixture loads a schema example file from the validation/schemas directory.
// This is a convenience wrapper for loading schema validation examples.
//
// Example: LoadSchemaFixture(t, "1.0.1", "snst_passed.json")
// loads validation/schemas/1.0.1/examples/snst_passed.json
func LoadSchemaFixture(t *testing.T, schemaDir, filename string) []byte {
	t.Helper()
	path := filepath.Join("validation", "schemas", schemaDir, "examples", filename)
	return LoadFixture(t, path)
}
