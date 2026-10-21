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

type CallSnippet struct {
	Expr         syntax.Expr
	ExprString   string
	Docstring    string
	Call         *syntax.CallExpr
	ModuleName   string
	FunctionName string
	Args         []syntax.Expr
}

type ParseCallSnippetOptions struct {
	ValidateExpressions []func(expr syntax.Expr) error
	RequireFunctionCall bool
	MinArgs             int
}

func ParseCallSnippet(source string, opts ...ParseCallSnippetOptions) (*CallSnippet, error) {
	// default options
	options := ParseCallSnippetOptions{
		RequireFunctionCall: true,
		MinArgs:             -1,
	}

	for _, opt := range opts {
		if len(opt.ValidateExpressions) > 0 {
			options.ValidateExpressions = append(options.ValidateExpressions, opt.ValidateExpressions...)
		}
		options.RequireFunctionCall = opt.RequireFunctionCall
		options.MinArgs = opt.MinArgs
	}

	snippet, err := parseExpressionSnippet(source)
	if err != nil {
		return nil, err
	}

	if snippet.expr == nil {
		return nil, fmt.Errorf("expression snippet is empty")
	}

	for _, validator := range options.ValidateExpressions {
		if err = validator(snippet.expr); err != nil {
			return nil, err
		}
	}

	result := &CallSnippet{
		Expr:       snippet.expr,
		ExprString: snippet.exprString,
		Docstring:  snippet.docstring,
	}

	if options.RequireFunctionCall {
		call, err := ValidateFunctionCall(snippet.expr, options.MinArgs)
		if err != nil {
			return nil, err
		}

		fnName, moduleName := ExtractFunctionName(call)
		if fnName == "" {
			return nil, fmt.Errorf("could not extract function name")
		}

		result.Call = call
		result.ModuleName = moduleName
		result.FunctionName = fnName
		result.Args = call.Args
	}

	return result, nil
}

type expressionSnippet struct {
	expr       syntax.Expr
	exprString string
	docstring  string
}

func parseExpressionSnippet(source string) (*expressionSnippet, error) {
	source = normalizeLeadingIndent(source)
	var fo syntax.FileOptions
	file, err := fo.Parse("expression.star", source, syntax.RetainComments)
	if err != nil {
		return nil, fmt.Errorf("parse error: %w", err)
	}

	result := &expressionSnippet{}
	if len(file.Stmts) == 0 {
		if comments := file.Comments(); comments != nil {
			result.docstring = joinComments(comments.After)
		}
		return result, nil
	}

	if len(file.Stmts) != 1 {
		return nil, fmt.Errorf("expected single expression statement, got %d", len(file.Stmts))
	}

	exprStmt, ok := file.Stmts[0].(*syntax.ExprStmt)
	if !ok {
		return nil, fmt.Errorf("expected expression statement, got %T", file.Stmts[0])
	}

	if comments := exprStmt.Comments(); comments != nil {
		result.docstring = joinComments(comments.Before)
	}

	result.expr = exprStmt.X
	result.exprString = FormatExpression(exprStmt.X)
	return result, nil
}

func joinComments(comments []syntax.Comment) string {
	if len(comments) == 0 {
		return ""
	}

	parts := make([]string, 0, len(comments))
	for _, comment := range comments {
		text := strings.TrimSpace(comment.Text)
		if after, found := strings.CutPrefix(text, "#"); found {
			text = strings.TrimSpace(after)
		}
		if text != "" {
			parts = append(parts, text)
		}
	}

	return strings.Join(parts, " ")
}

func normalizeLeadingIndent(source string) string {
	lines := strings.Split(source, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}

		lines[i] = strings.TrimLeft(line, " \t")
		if !strings.HasPrefix(strings.TrimLeft(line, " \t"), "#") {
			break
		}
	}

	return strings.Join(lines, "\n")
}

// NormalizeExpression normalizes whitespace in a Starlark expression for comparison.
func NormalizeExpression(expr string) string {
	var fo syntax.FileOptions
	parsed, err := fo.ParseExpr("", expr, 0)
	if err != nil {
		// If parsing fails, return trimmed original
		return strings.TrimSpace(expr)
	}

	return FormatExpression(parsed)
}

// FormatExpression formats a Starlark expression with normalized whitespace.
func FormatExpression(expr syntax.Expr) string {
	var buf strings.Builder
	writeExpr(&buf, expr)
	return buf.String()
}

// writeExpr writes an expression to a string builder with normalized formatting
func writeExpr(buf *strings.Builder, expr syntax.Expr) {
	switch e := expr.(type) {
	case *syntax.CallExpr:
		writeExpr(buf, e.Fn)
		buf.WriteString("(")
		for i, arg := range e.Args {
			if i > 0 {
				buf.WriteString(",")
			}
			writeExpr(buf, arg)
		}
		buf.WriteString(")")

	case *syntax.DotExpr:
		writeExpr(buf, e.X)
		buf.WriteString(".")
		buf.WriteString(e.Name.Name)

	case *syntax.Ident:
		buf.WriteString(e.Name)

	case *syntax.Literal:
		buf.WriteString(e.Raw)

	case *syntax.BinaryExpr:
		writeExpr(buf, e.X)
		buf.WriteString(e.Op.String())
		writeExpr(buf, e.Y)

	case *syntax.UnaryExpr:
		buf.WriteString(e.Op.String())
		writeExpr(buf, e.X)

	case *syntax.ParenExpr:
		buf.WriteString("(")
		writeExpr(buf, e.X)
		buf.WriteString(")")

	case *syntax.ListExpr:
		buf.WriteString("[")
		for i, elem := range e.List {
			if i > 0 {
				buf.WriteString(",")
			}
			writeExpr(buf, elem)
		}
		buf.WriteString("]")

	case *syntax.TupleExpr:
		buf.WriteString("(")
		for i, elem := range e.List {
			if i > 0 {
				buf.WriteString(",")
			}
			writeExpr(buf, elem)
		}
		buf.WriteString(")")

	case *syntax.DictExpr:
		buf.WriteString("{")
		for i, entry := range e.List {
			if i > 0 {
				buf.WriteString(",")
			}
			if dictEntry, ok := entry.(*syntax.DictEntry); ok {
				writeExpr(buf, dictEntry.Key)
				buf.WriteString(":")
				writeExpr(buf, dictEntry.Value)
			}
		}
		buf.WriteString("}")

	case *syntax.IndexExpr:
		writeExpr(buf, e.X)
		buf.WriteString("[")
		writeExpr(buf, e.Y)
		buf.WriteString("]")

	case *syntax.SliceExpr:
		writeExpr(buf, e.X)
		buf.WriteString("[")
		if e.Lo != nil {
			writeExpr(buf, e.Lo)
		}
		buf.WriteString(":")
		if e.Hi != nil {
			writeExpr(buf, e.Hi)
		}
		if e.Step != nil {
			buf.WriteString(":")
			writeExpr(buf, e.Step)
		}
		buf.WriteString("]")

	case *syntax.Comprehension:
		// Simple format for comprehensions
		buf.WriteString("[")
		writeExpr(buf, e.Body)
		for _, clause := range e.Clauses {
			buf.WriteString(" ")
			if forClause, ok := clause.(*syntax.ForClause); ok {
				buf.WriteString("for ")
				writeExpr(buf, forClause.Vars)
				buf.WriteString(" in ")
				writeExpr(buf, forClause.X)
			} else if ifClause, ok := clause.(*syntax.IfClause); ok {
				buf.WriteString("if ")
				writeExpr(buf, ifClause.Cond)
			}
		}
		buf.WriteString("]")

	case *syntax.CondExpr:
		writeExpr(buf, e.True)
		buf.WriteString(" if ")
		writeExpr(buf, e.Cond)
		buf.WriteString(" else ")
		writeExpr(buf, e.False)

	default:
		// Fallback for any other expression types
		fmt.Fprintf(buf, "%v", e)
	}
}

// ParseExpression parses a Starlark expression string and returns the AST.
func ParseExpression(expr string) (syntax.Expr, error) {
	var fo syntax.FileOptions
	return fo.ParseExpr("", expr, 0)
}
