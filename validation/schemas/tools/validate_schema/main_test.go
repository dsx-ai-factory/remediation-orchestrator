// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/xeipuuv/gojsonschema"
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
				result, validateErr := compiled.Validate(gojsonschema.NewReferenceLoader(fileReference(input)))
				if validateErr != nil {
					t.Fatal(validateErr)
				}
				if result.Valid() != (data == "42") {
					t.Fatalf("validation for %s = %v", data, result.Valid())
				}
			}
		})
	}
}
