// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// bundle_schema produces a single-document JSON Schema for 2.0.0 by merging
// screen_test_results_schema.json and definitions/*.json. The output is the SOT for
// validation: validators load this file only, with no runtime merge or mutation.
//
//	Run from repo root: go run ./validation/schemas/tools/bundle_schema \
//	  validation/schemas/2.0.0/screen_test_results_schema.json \
//	  validation/schemas/2.0.0/definitions \
//	  validation/schemas/2.0.0/screen_test_results_schema.bundled.json
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintf(os.Stderr, "Usage: bundle_schema <main_schema.json> <definitions_dir> <output.bundled.json>\n")
		os.Exit(1)
	}
	mainPath := os.Args[1]
	defsDir := os.Args[2]
	outPath := os.Args[3]

	mainData, err := os.ReadFile(mainPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read main schema: %v\n", err)
		os.Exit(1)
	}
	var root map[string]interface{}
	if parseErr := json.Unmarshal(mainData, &root); parseErr != nil {
		fmt.Fprintf(os.Stderr, "parse main schema: %v\n", parseErr)
		os.Exit(1)
	}

	defs := make(map[string]interface{})
	entries, err := os.ReadDir(defsDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read definitions dir: %v\n", err)
		os.Exit(1)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, readErr := os.ReadFile(filepath.Join(defsDir, e.Name()))
		if readErr != nil {
			fmt.Fprintf(os.Stderr, "read %s: %v\n", e.Name(), readErr)
			os.Exit(1)
		}
		var obj map[string]interface{}
		if parseErr := json.Unmarshal(data, &obj); parseErr != nil {
			fmt.Fprintf(os.Stderr, "parse %s: %v\n", e.Name(), parseErr)
			os.Exit(1)
		}
		// Drop $id and $schema so inlined definitions are not tied to original URIs or dialect;
		// the bundled document is loaded as a single file with local refs only.
		delete(obj, "$id")
		delete(obj, "$schema")
		if nested, ok := obj["definitions"].(map[string]interface{}); ok {
			for k, v := range nested {
				defs[k] = v
			}
			delete(obj, "definitions")
		}
		name := strings.TrimSuffix(e.Name(), ".json")
		defs[name] = obj
	}
	root["definitions"] = defs
	// Same as above: no document identity or dialect in the output; validators use the file as-is.
	delete(root, "$id")
	delete(root, "$schema")
	rewriteRelativeRefsAsEmbedded(root)

	out, err := json.MarshalIndent(root, "", "    ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal: %v\n", err)
		os.Exit(1)
	}
	if writeErr := os.WriteFile(outPath, out, 0o644); writeErr != nil {
		fmt.Fprintf(os.Stderr, "write %s: %v\n", outPath, writeErr)
		os.Exit(1)
	}
	fmt.Printf("Wrote %s\n", outPath)
}

func rewriteRelativeRefsAsEmbedded(obj interface{}) {
	switch v := obj.(type) {
	case map[string]interface{}:
		if ref, ok := v["$ref"].(string); ok && ref != "" && !strings.HasPrefix(ref, "#") {
			name := ref
			if idx := strings.LastIndex(name, "/"); idx >= 0 {
				name = name[idx+1:]
			}
			if strings.HasSuffix(name, ".json") {
				v["$ref"] = "#/definitions/" + strings.TrimSuffix(name, ".json")
			}
		}
		for _, val := range v {
			rewriteRelativeRefsAsEmbedded(val)
		}
	case []interface{}:
		for _, item := range v {
			rewriteRelativeRefsAsEmbedded(item)
		}
	}
}
