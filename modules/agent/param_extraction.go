// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package agent

import (
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/syntax"
)

// ExtractParamCallsFromFile extracts param() calls from a parsed Starlark file.
func ExtractParamCallsFromFile(file *syntax.File) (map[string][]string, error) {
	requiredParams := make(map[string][]string)
	seenParams := make(map[string]map[string]bool)

	var walkErr error
	syntax.Walk(file, func(node syntax.Node) bool {
		if walkErr != nil {
			return false
		}

		if call, ok := node.(*syntax.CallExpr); ok {
			if ident, ok := call.Fn.(*syntax.Ident); ok && ident.Name == "param" {
				module, key, ok := parseParamCall(call)
				if ok {
					if seenParams[module] == nil {
						seenParams[module] = make(map[string]bool)
					}

					if !seenParams[module][key] {
						requiredParams[module] = append(requiredParams[module], key)
						seenParams[module][key] = true
					}
				}
			}
		}
		return true
	})

	if walkErr != nil {
		return nil, walkErr
	}

	return requiredParams, nil
}

// ExtractParamCallsFromExpr extracts param() calls from a Starlark expression.
func ExtractParamCallsFromExpr(expr syntax.Expr) map[string][]string {
	params := make(map[string][]string)
	seen := make(map[string]map[string]bool)

	extractParamCallsRecursive(expr, params, seen)
	return params
}

// parseParamCall parses a param(module, key) call and returns the module, key, and success status.
func parseParamCall(call *syntax.CallExpr) (module, key string, ok bool) {
	if len(call.Args) < 2 {
		return "", "", false
	}

	modLit, modOk := call.Args[0].(*syntax.Literal)
	keyLit, keyOk := call.Args[1].(*syntax.Literal)

	if !modOk || !keyOk {
		return "", "", false
	}

	modStr, modIsStr := modLit.Value.(string)
	keyStr, keyIsStr := keyLit.Value.(string)

	if !modIsStr || !keyIsStr {
		return "", "", false
	}

	return modStr, keyStr, true
}

// extractParamCallsRecursive recursively extracts param() calls from an expression
func extractParamCallsRecursive(expr syntax.Expr, params map[string][]string, seen map[string]map[string]bool) {
	switch e := expr.(type) {
	case *syntax.CallExpr:
		// Check if this is a param() call
		if ident, ok := e.Fn.(*syntax.Ident); ok && ident.Name == "param" {
			if len(e.Args) == 2 {
				if modLit, ok := e.Args[0].(*syntax.Literal); ok {
					if keyLit, ok := e.Args[1].(*syntax.Literal); ok {
						module := strings.Trim(modLit.Raw, `"'`)
						key := strings.Trim(keyLit.Raw, `"'`)

						if seen[module] == nil {
							seen[module] = make(map[string]bool)
						}
						if !seen[module][key] {
							params[module] = append(params[module], key)
							seen[module][key] = true
						}
					}
				}
			}
		}

		// Recurse into function and arguments
		extractParamCallsRecursive(e.Fn, params, seen)
		for _, arg := range e.Args {
			extractParamCallsRecursive(arg, params, seen)
		}

	case *syntax.ListExpr:
		for _, elem := range e.List {
			extractParamCallsRecursive(elem, params, seen)
		}

	case *syntax.TupleExpr:
		for _, elem := range e.List {
			extractParamCallsRecursive(elem, params, seen)
		}

	case *syntax.DictExpr:
		for _, entry := range e.List {
			if dictEntry, ok := entry.(*syntax.DictEntry); ok {
				extractParamCallsRecursive(dictEntry.Key, params, seen)
				extractParamCallsRecursive(dictEntry.Value, params, seen)
			}
		}

	case *syntax.BinaryExpr:
		extractParamCallsRecursive(e.X, params, seen)
		extractParamCallsRecursive(e.Y, params, seen)

	case *syntax.UnaryExpr:
		extractParamCallsRecursive(e.X, params, seen)

	case *syntax.DotExpr:
		extractParamCallsRecursive(e.X, params, seen)

	case *syntax.IndexExpr:
		extractParamCallsRecursive(e.X, params, seen)
		extractParamCallsRecursive(e.Y, params, seen)

	case *syntax.SliceExpr:
		extractParamCallsRecursive(e.X, params, seen)
		if e.Lo != nil {
			extractParamCallsRecursive(e.Lo, params, seen)
		}
		if e.Hi != nil {
			extractParamCallsRecursive(e.Hi, params, seen)
		}
		if e.Step != nil {
			extractParamCallsRecursive(e.Step, params, seen)
		}

	case *syntax.Comprehension:
		extractParamCallsRecursive(e.Body, params, seen)
		for _, clause := range e.Clauses {
			if forClause, ok := clause.(*syntax.ForClause); ok {
				extractParamCallsRecursive(forClause.X, params, seen)
			} else if ifClause, ok := clause.(*syntax.IfClause); ok {
				extractParamCallsRecursive(ifClause.Cond, params, seen)
			}
		}

	case *syntax.ParenExpr:
		extractParamCallsRecursive(e.X, params, seen)

	case *syntax.CondExpr:
		extractParamCallsRecursive(e.Cond, params, seen)
		extractParamCallsRecursive(e.True, params, seen)
		extractParamCallsRecursive(e.False, params, seen)

	case *syntax.Literal, *syntax.Ident:
	}
}
