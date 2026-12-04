// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidationFromEscapedFilesystemPaths(t *testing.T) {
	for _, modular := range []bool{false, true} {
		name := "single"
		if modular {
			name = "modular"
		}
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "repository+ with #percent%")
			if err := os.MkdirAll(filepath.Join(root, "definitions"), 0o755); err != nil {
				t.Fatal(err)
			}
			schema := `{"type":"integer","minimum":1}`
			if modular {
				schema = `{"$id":"https://example.com/schema","$ref":"https://example.com/schema/definitions/value.json"}`
				definition := `{"type":"integer","minimum":1}`
				if err := os.WriteFile(filepath.Join(root, "definitions", "value.json"), []byte(definition), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			schemaPath := filepath.Join(root, "schema.json")
			if err := os.WriteFile(schemaPath, []byte(schema), 0o644); err != nil {
				t.Fatal(err)
			}
			compiled, err := loadSchema(schemaPath)
			if err != nil {
				t.Fatal(err)
			}
			for _, data := range []string{"42", "0"} {
				input := filepath.Join(root, "input.json")
				if err = os.WriteFile(input, []byte(data), 0o644); err != nil {
					t.Fatal(err)
				}
				validationErr, readErr := validateFile(compiled, input)
				if readErr != nil {
					t.Fatal(readErr)
				}
				if (validationErr == nil) != (data == "42") {
					t.Fatalf("validation for %s = %v", data, validationErr)
				}
			}
		})
	}
}

// TestCollectViolations_RefDetail checks that a rule reached through $ref is attributed
// to the value and the rule that failed, not reported as the reference's generic
// "validation failed".
func TestCollectViolations_RefDetail(t *testing.T) {
	dir := t.TempDir()
	schema := `{"$schema":"http://json-schema.org/draft-07/schema#","type":"object","properties":{"results":{"type":"array","items":{"$ref":"#/definitions/result"}}},"definitions":{"result":{"type":"object","required":["test_name"],"properties":{"test_name":{"type":"string"}}}}}`
	if err := os.WriteFile(filepath.Join(dir, "schema.json"), []byte(schema), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data.json"), []byte(`{"results":[{"test_name":7},{}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := loadSchema(filepath.Join(dir, "schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	ve, err := validateFile(s, filepath.Join(dir, "data.json"))
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]string)
	for _, v := range collectViolations(ve, nil, true) {
		got[v.location] = v.message
	}
	for loc, want := range map[string]string{
		"/results/0/test_name": "got number, want string",
		"/results/1":           "missing property 'test_name'",
	} {
		if got[loc] != want {
			t.Errorf("violation at %s = %q, want %q; all: %+v", loc, got[loc], want, got)
		}
	}
}

// TestDefinitionWithDistinctID checks that a $ref to a definition's retrieval URL still
// resolves when the definition file declares a $id different from that URL.
func TestDefinitionWithDistinctID(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "definitions"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Definition declares a $id that differs from its retrieval URL.
	definition := `{"$id":"https://example.com/types/positive-integer","type":"integer","minimum":1}`
	if err := os.WriteFile(filepath.Join(root, "definitions", "value.json"), []byte(definition), 0o644); err != nil {
		t.Fatal(err)
	}
	// Main schema references the definition by retrieval URL, not by $id.
	schema := `{"$id":"https://example.com/schema","$ref":"https://example.com/schema/definitions/value.json"}`
	schemaPath := filepath.Join(root, "schema.json")
	if err := os.WriteFile(schemaPath, []byte(schema), 0o644); err != nil {
		t.Fatal(err)
	}
	compiled, err := loadSchema(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		data  string
		valid bool
	}{
		{"42", true},
		{"0", false},
	} {
		input := filepath.Join(root, "input.json")
		if err := os.WriteFile(input, []byte(tc.data), 0o644); err != nil {
			t.Fatal(err)
		}
		validationErr, readErr := validateFile(compiled, input)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if (validationErr == nil) != tc.valid {
			t.Errorf("data %s: valid=%v, got error %v", tc.data, tc.valid, validationErr)
		}
	}
}

func TestValidateFile_InputErrors(t *testing.T) {
	dir := t.TempDir()
	schemaPath := filepath.Join(dir, "schema.json")
	if err := os.WriteFile(schemaPath, []byte(`{"type":"integer"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	schema, err := loadSchema(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	if violation, err := validateFile(schema, filepath.Join(dir, "missing.json")); err == nil || violation != nil {
		t.Fatalf("missing file = %v, %v; want an input error", violation, err)
	}
	path := filepath.Join(dir, "malformed.json")
	if err := os.WriteFile(path, []byte(`{"unfinished":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if violation, err := validateFile(schema, path); err == nil || violation != nil {
		t.Fatalf("malformed JSON = %v, %v; want an input error", violation, err)
	}
}
