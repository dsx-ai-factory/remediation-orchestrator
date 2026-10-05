// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptprepare

import (
	"fmt"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/syntax"
)

var fileOptions = &syntax.FileOptions{
	Set:       true,
	Recursion: true,
}

// namePos is a name and its position in the file (for ordering).
// fromDef is true for names bound by DefStmt (functions); they are visible file-wide in Starlark.
type namePos struct {
	name    string
	pos     syntax.Position
	fromDef bool
}

func posBefore(a, b syntax.Position) bool {
	if a.Line != b.Line {
		return a.Line < b.Line
	}
	return a.Col < b.Col
}

func isAllUpperCaseName(name string) bool {
	if name == "" {
		return false
	}
	hasLetter := false
	for _, c := range name {
		switch {
		case c >= 'A' && c <= 'Z':
			hasLetter = true
		case c >= '0' && c <= '9', c == '_':
		default:
			return false
		}
	}
	return hasLetter
}

func isConfigStyleConstant(name string) bool {
	return len(name) >= 2 && isAllUpperCaseName(name) && strings.ContainsRune(name, '_')
}

func collectUsesAndBinds(file *syntax.File) (uses, binds []namePos) {
	var walk func(n syntax.Node, inStore bool)
	walk = func(n syntax.Node, inStore bool) {
		if n == nil {
			return
		}
		switch n := n.(type) {
		case *syntax.File:
			for _, s := range n.Stmts {
				walk(s, false)
			}
		case *syntax.ExprStmt:
			walk(n.X, false)
		case *syntax.AssignStmt:
			walk(n.LHS, true)
			walk(n.RHS, false)
		case *syntax.DefStmt:
			if n.Name != nil {
				binds = append(binds, namePos{n.Name.Name, n.Name.NamePos, true})
			}
			for _, p := range n.Params {
				walk(p, true)
			}
			for _, s := range n.Body {
				walk(s, false)
			}
		case *syntax.ForStmt:
			walk(n.Vars, true)
			walk(n.X, false)
			for _, s := range n.Body {
				walk(s, false)
			}
		case *syntax.LoadStmt:
			walk(n.Module, false)
			for _, id := range n.To {
				binds = append(binds, namePos{id.Name, id.NamePos, false})
			}
		case *syntax.Ident:
			if inStore {
				binds = append(binds, namePos{n.Name, n.NamePos, false})
			} else {
				uses = append(uses, namePos{n.Name, n.NamePos, false})
			}
		case *syntax.LambdaExpr:
			for _, p := range n.Params {
				walk(p, true)
			}
			walk(n.Body, false)
		case *syntax.ForClause:
			walk(n.Vars, true)
			walk(n.X, false)
		case *syntax.TupleExpr:
			for _, e := range n.List {
				walk(e, inStore)
			}
		case *syntax.IfStmt:
			walk(n.Cond, false)
			for _, s := range n.True {
				walk(s, false)
			}
			for _, s := range n.False {
				walk(s, false)
			}
		case *syntax.WhileStmt:
			walk(n.Cond, false)
			for _, s := range n.Body {
				walk(s, false)
			}
		case *syntax.ReturnStmt:
			if n.Result != nil {
				walk(n.Result, false)
			}
		case *syntax.BranchStmt:
		case *syntax.CallExpr:
			walk(n.Fn, false)
			for _, arg := range n.Args {
				if bin, ok := arg.(*syntax.BinaryExpr); ok && bin.Op == syntax.EQ {
					walk(bin.Y, false)
				} else {
					walk(arg, false)
				}
			}
		case *syntax.DotExpr:
			walk(n.X, false)
		case *syntax.ParenExpr:
			walk(n.X, inStore)
		case *syntax.BinaryExpr:
			walk(n.X, inStore)
			walk(n.Y, false)
		case *syntax.ListExpr:
			for _, e := range n.List {
				walk(e, false)
			}
		case *syntax.DictExpr:
			for _, e := range n.List {
				walk(e, false)
			}
		case *syntax.DictEntry:
			walk(n.Key, false)
			walk(n.Value, false)
		case *syntax.UnaryExpr:
			walk(n.X, false)
		case *syntax.IndexExpr:
			walk(n.X, false)
			walk(n.Y, false)
		case *syntax.SliceExpr:
			walk(n.X, false)
			if n.Lo != nil {
				walk(n.Lo, false)
			}
			if n.Hi != nil {
				walk(n.Hi, false)
			}
			if n.Step != nil {
				walk(n.Step, false)
			}
		case *syntax.CondExpr:
			walk(n.Cond, false)
			walk(n.True, false)
			walk(n.False, false)
		case *syntax.Comprehension:
			walk(n.Body, false)
			for _, c := range n.Clauses {
				switch c := c.(type) {
				case *syntax.ForClause:
					walk(c.Vars, true)
					walk(c.X, false)
				case *syntax.IfClause:
					walk(c.Cond, false)
				}
			}
		default:
			syntax.Walk(n, func(node syntax.Node) bool {
				if node == nil {
					return false
				}
				if id, ok := node.(*syntax.Ident); ok {
					uses = append(uses, namePos{id.Name, id.NamePos, false})
					return false
				}
				return true
			})
		}
	}
	walk(file, false)
	return uses, binds
}

// validateScriptVariables parses the script and checks that every UPPER_CASE
// (config-style) variable used is defined earlier in the file, and that no
// config-style variable is bound more than once (Starlark disallows reassignment).
// Non-uppercase names (modules, builtins) are assumed runtime-provided and not checked.
func validateScriptVariables(contents string, filename string) error {
	file, err := fileOptions.Parse(filename, contents, syntax.RetainComments)
	if err != nil {
		return fmt.Errorf("parse: %w", err)
	}
	uses, binds := collectUsesAndBinds(file)

	// Check for redefined config-style variables (first occurrence wins; report later ones).
	seen := make(map[string]syntax.Position)
	for _, b := range binds {
		if !isConfigStyleConstant(b.name) {
			continue
		}
		if first, ok := seen[b.name]; ok {
			return fmt.Errorf("%s:%d:%d: redefined variable %q (first defined at %d:%d)", filename, b.pos.Line, b.pos.Col, b.name, first.Line, first.Col)
		}
		seen[b.name] = b.pos
	}

	for _, u := range uses {
		if !isConfigStyleConstant(u.name) {
			continue
		}
		var found bool
		for _, b := range binds {
			if b.name != u.name {
				continue
			}
			if b.fromDef || posBefore(b.pos, u.pos) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%s:%d:%d: undefined variable %q (config/template must define UPPER_CASE names)", filename, u.pos.Line, u.pos.Col, u.name)
		}
	}
	return nil
}

// validateConfigVariables parses the config script and checks that every variable
// definition (assignment) uses a UPPER_CASE (config-style) name. Defs and load
// targets are not checked.
func validateConfigVariables(contents string, filename string) error {
	file, err := fileOptions.Parse(filename, contents, syntax.RetainComments)
	if err != nil {
		return fmt.Errorf("parse: %w", err)
	}
	_, binds := collectUsesAndBinds(file)
	for _, b := range binds {
		if b.fromDef {
			continue
		}
		if !isAllUpperCaseName(b.name) {
			return fmt.Errorf("%s:%d:%d: config must only define UPPER_CASE variables, got %q", filename, b.pos.Line, b.pos.Col, b.name)
		}
	}
	return nil
}
