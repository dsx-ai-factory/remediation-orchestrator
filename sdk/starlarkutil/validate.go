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
	"slices"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/syntax"
)

// CountFunctionCalls counts the number of function calls to specific functions in an expression.
// This is useful for validating that certain functions are called the expected number of times.
func CountFunctionCalls(expr syntax.Expr, functionNames []string) int {
	fnSet := make(map[string]bool)
	for _, name := range functionNames {
		fnSet[name] = true
	}
	return countCallsRecursive(expr, fnSet)
}

// CountAllFunctionCalls counts ALL function calls in an expression, regardless of function name.
// This is useful for validating that no function calls exist in certain contexts.
func CountAllFunctionCalls(expr syntax.Expr) int {
	return countCallsRecursive(expr, nil) // nil means count all calls
}

// CountFunctionCallsInArguments counts ALL function calls within the arguments of a CallExpr.
// This is specifically useful for validating choose() arguments contain no function calls.
func CountFunctionCallsInArguments(call *syntax.CallExpr) int {
	count := 0
	for _, arg := range call.Args {
		count += countCallsRecursive(arg, nil)
	}
	return count
}

// countCallsRecursive recursively counts function calls in an expression.
// If functionNames is nil, counts all function calls.
// If functionNames is provided, only counts calls to those specific functions.
func countCallsRecursive(expr syntax.Expr, functionNames map[string]bool) int {
	switch e := expr.(type) {
	case *syntax.CallExpr:
		count := 0

		// If no filter is provided (nil), count all calls
		if functionNames == nil {
			count = 1
		} else {
			// Check if this call matches our filter
			switch fn := e.Fn.(type) {
			case *syntax.Ident:
				if functionNames[fn.Name] {
					count = 1
				}
			case *syntax.DotExpr:
				// For module.function calls, check the function name
				if functionNames[fn.Name.Name] {
					count = 1
				}
			}
		}

		// Count calls in the function expression itself (for chained calls)
		count += countCallsRecursive(e.Fn, functionNames)

		// Count calls in arguments
		for _, arg := range e.Args {
			count += countCallsRecursive(arg, functionNames)
		}
		return count

	case *syntax.BinaryExpr:
		return countCallsRecursive(e.X, functionNames) + countCallsRecursive(e.Y, functionNames)

	case *syntax.UnaryExpr:
		return countCallsRecursive(e.X, functionNames)

	case *syntax.ListExpr:
		count := 0
		for _, elem := range e.List {
			count += countCallsRecursive(elem, functionNames)
		}
		return count

	case *syntax.TupleExpr:
		count := 0
		for _, elem := range e.List {
			count += countCallsRecursive(elem, functionNames)
		}
		return count

	case *syntax.DictExpr:
		count := 0
		for _, entry := range e.List {
			dictEntry := entry.(*syntax.DictEntry)
			count += countCallsRecursive(dictEntry.Key, functionNames)
			count += countCallsRecursive(dictEntry.Value, functionNames)
		}
		return count

	case *syntax.CondExpr:
		return countCallsRecursive(e.Cond, functionNames) +
			countCallsRecursive(e.True, functionNames) +
			countCallsRecursive(e.False, functionNames)

	case *syntax.Comprehension:
		count := countCallsRecursive(e.Body, functionNames)
		for _, clause := range e.Clauses {
			if forClause, ok := clause.(*syntax.ForClause); ok {
				count += countCallsRecursive(forClause.X, functionNames)
			} else if ifClause, ok := clause.(*syntax.IfClause); ok {
				count += countCallsRecursive(ifClause.Cond, functionNames)
			}
		}
		return count

	case *syntax.ParenExpr:
		return countCallsRecursive(e.X, functionNames)

	case *syntax.IndexExpr:
		return countCallsRecursive(e.X, functionNames) + countCallsRecursive(e.Y, functionNames)

	case *syntax.SliceExpr:
		count := countCallsRecursive(e.X, functionNames)
		if e.Lo != nil {
			count += countCallsRecursive(e.Lo, functionNames)
		}
		if e.Hi != nil {
			count += countCallsRecursive(e.Hi, functionNames)
		}
		if e.Step != nil {
			count += countCallsRecursive(e.Step, functionNames)
		}
		return count

	case *syntax.DotExpr:
		return countCallsRecursive(e.X, functionNames)

	default:
		return 0
	}
}

// UnwrapParenExpr unwraps any number of nested ParenExpr wrappers to get the underlying expression.
// For example, ((test_tool())) becomes test_tool().
func UnwrapParenExpr(expr syntax.Expr) syntax.Expr {
	for {
		if paren, ok := expr.(*syntax.ParenExpr); ok {
			expr = paren.X
		} else {
			return expr
		}
	}
}

// ValidateSingleExpression validates that code is a single expression statement.
func ValidateSingleExpression(src string) (syntax.Expr, error) {
	var fo syntax.FileOptions
	file, err := fo.Parse("validation.star", src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse error: %w", err)
	}

	if len(file.Stmts) != 1 {
		return nil, fmt.Errorf("expected single statement, got %d", len(file.Stmts))
	}

	exprStmt, ok := file.Stmts[0].(*syntax.ExprStmt)
	if !ok {
		return nil, fmt.Errorf("expected expression statement, got %T", file.Stmts[0])
	}

	return exprStmt.X, nil
}

func ValidateFunctionCall(expr syntax.Expr, expectedArgs int) (*syntax.CallExpr, error) {
	unwrapped := UnwrapParenExpr(expr)

	call, ok := unwrapped.(*syntax.CallExpr)
	if !ok {
		return nil, fmt.Errorf("expected function call, got %T", unwrapped)
	}

	if expectedArgs >= 0 && len(call.Args) != expectedArgs {
		return nil, fmt.Errorf("expected %d arguments, got %d", expectedArgs, len(call.Args))
	}

	return call, nil
}

// ExtractTopLevelFunctionCall validates that an expression is a direct top-level function call
func ExtractTopLevelFunctionCall(expr syntax.Expr) (*syntax.CallExpr, string, error) {
	unwrapped := UnwrapParenExpr(expr)
	call, ok := unwrapped.(*syntax.CallExpr)
	if !ok {
		return nil, "", fmt.Errorf("not a direct function call")
	}

	fnName, _ := ExtractFunctionName(call)
	if fnName == "" {
		return nil, "", fmt.Errorf("not a direct function call")
	}

	return call, fnName, nil
}

// ValidateFunctionInList checks if a function name is in the allowed list.
func ValidateFunctionInList(fnName string, allowedFunctions []string) error {
	if !slices.Contains(allowedFunctions, fnName) {
		return fmt.Errorf("function %q is not in allowed list", fnName)
	}
	return nil
}

// ExtractFunctionName extracts the function name from a call expression.
// Returns the function name and module name (if it's a module.function call).
func ExtractFunctionName(call *syntax.CallExpr) (fnName string, moduleName string) {
	switch fn := call.Fn.(type) {
	case *syntax.Ident:
		return fn.Name, ""
	case *syntax.DotExpr:
		if ident, ok := fn.X.(*syntax.Ident); ok {
			return fn.Name.Name, ident.Name
		}
	}
	return "", ""
}

// ValidateNoDangerousOperations checks that an expression doesn't contain dangerous operations
func ValidateNoDangerousOperations(expr syntax.Expr) error {
	dangerousFunctions := map[string]bool{
		"load":    true,
		"getattr": true,
		"dir":     true,
		"globals": true,
	}

	var walkErr error
	syntax.Walk(expr, func(node syntax.Node) bool {
		if walkErr != nil {
			return false
		}

		if call, ok := node.(*syntax.CallExpr); ok {
			var fnName string

			switch fn := call.Fn.(type) {
			case *syntax.Ident:
				fnName = fn.Name
			}
			if dangerousFunctions[fnName] {
				walkErr = fmt.Errorf("forbidden operation %q is not allowed - only safe operations can be used", fnName)
				return false
			}
		}

		return true
	})

	return walkErr
}

// ValidateNoDangerousStmt checks that a statement doesn't contain dangerous operations.
func ValidateNoDangerousStmt(stmt syntax.Stmt) error {
	var walkErr error
	syntax.Walk(stmt, func(node syntax.Node) bool {
		if walkErr != nil {
			return false
		}

		// Check for expressions within the statement
		if expr, ok := node.(syntax.Expr); ok {
			if err := ValidateNoDangerousOperations(expr); err != nil {
				walkErr = err
				return false
			}
		}

		return true
	})
	return walkErr
}
