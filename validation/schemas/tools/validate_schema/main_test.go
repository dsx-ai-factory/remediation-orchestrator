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
