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

type FunctionInfo struct {
	Name      string
	Docstring string
	Params    []string
	File      *syntax.File
}

type ParseFunctionOptions struct {
	ValidateStatements []func(stmt syntax.Stmt) error
}

func ParseFunction(src string, opts ...ParseFunctionOptions) (*FunctionInfo, error) {
	src = normalizeLeadingIndent(src)
	var fo syntax.FileOptions
	file, err := fo.Parse("function.star", src, syntax.RetainComments)
	if err != nil {
		return nil, fmt.Errorf("parse error: %w", err)
	}

	var def *syntax.DefStmt
	defCount := 0
	hasOtherTopLevel := false

	for _, stmt := range file.Stmts {
		switch s := stmt.(type) {
		case *syntax.DefStmt:
			defCount++
			if defCount == 1 {
				def = s
			}
		default:
			hasOtherTopLevel = true
		}
	}

	if defCount == 0 {
		return nil, fmt.Errorf("no function definition found")
	}
	if defCount > 1 {
		return nil, fmt.Errorf("multiple function definitions found (expected 1, got %d)", defCount)
	}
	if hasOtherTopLevel {
		return nil, fmt.Errorf("only a single function definition is allowed at top-level")
	}

	info := &FunctionInfo{
		Name: def.Name.Name,
		File: file,
	}

	for _, param := range def.Params {
		if ident, ok := param.(*syntax.Ident); ok {
			info.Params = append(info.Params, ident.Name)
		}
	}

	if len(def.Body) > 0 {
		if exprStmt, ok := def.Body[0].(*syntax.ExprStmt); ok {
			if lit, ok := exprStmt.X.(*syntax.Literal); ok {
				if str, ok := lit.Value.(string); ok {
					info.Docstring = strings.TrimSpace(str)
				}
			}
		}
	}

	for _, opt := range opts {
		for _, validator := range opt.ValidateStatements {
			for _, stmt := range def.Body {
				if err = validator(stmt); err != nil {
					return nil, fmt.Errorf("function %q validation failed: %w", def.Name.Name, err)
				}
			}
		}
	}

	return info, nil
}
