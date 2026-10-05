// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package starlarkutil

import (
	"fmt"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/syntax"
)

// ResolveBoundFunctionSources resolves the final (last-write-wins) function sources for a set of names,
// according to Starlark statement order semantics within a single file.
//
// It processes the file's top-level statements in order and applies:
// - load("mod.star", "...") bindings: bind local name to the loaded function's source (if resolvable)
// - def name(): bindings: bind name to the locally defined function's source
//
// Names not present in wanted are ignored.
//
// resolveImported should return the source for a function named `from` in module `module`.
// If the loaded symbol is not a function, it should return ok=false.
func ResolveBoundFunctionSources(
	filename string,
	contents string,
	wanted map[string]struct{},
	resolveImported func(module, from string) (source string, ok bool),
) (map[string]string, error) {
	if len(wanted) == 0 {
		return map[string]string{}, nil
	}

	opts := &syntax.FileOptions{
		Set:       true,
		Recursion: true,
	}
	f, err := opts.Parse(filename, contents, 0)
	if err != nil {
		return nil, fmt.Errorf("failed to parse script: %w", err)
	}

	// Track last binding for each wanted name.
	// Empty string means "bound but not to a function source we can provide" (e.g. loaded non-function).
	bound := make(map[string]string, len(wanted))

	for _, stmt := range f.Stmts {
		switch s := stmt.(type) {
		case *syntax.LoadStmt:
			module := strings.TrimSpace(s.ModuleName())
			for i := 0; i < len(s.To) && i < len(s.From); i++ {
				local := s.To[i].Name
				remote := s.From[i].Name
				if _, ok := wanted[local]; !ok {
					continue
				}
				if resolveImported == nil {
					// Keep deterministic behavior: record as unresolved.
					bound[local] = ""
					continue
				}
				if src, ok := resolveImported(module, remote); ok {
					bound[local] = src
				} else {
					// Symbol exists at runtime but isn't a function we can expose as a tool.
					bound[local] = ""
				}
			}

		case *syntax.DefStmt:
			name := s.Name.Name
			if _, ok := wanted[name]; !ok {
				continue
			}
			bound[name] = ExtractFunctionSourceFromDef(s, contents)
		}
	}

	return bound, nil
}
