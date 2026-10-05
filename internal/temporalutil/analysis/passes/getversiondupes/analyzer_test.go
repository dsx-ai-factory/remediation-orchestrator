// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package getversiondupes

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bazelbuild/rules_go/go/runfiles"
	"golang.org/x/tools/go/analysis"
)

func TestDuplicateLiteral(t *testing.T) {
	result := runAnalyzer(
		t,
		"dupeliteral",
		loadFixture(t, "dupeliteral.go"),
		map[string]*types.Package{
			"go.temporal.io/sdk/workflow": mustWorkflowPackage(t),
		},
		nil,
	)

	assertDiagnosticCount(t, result.Diagnostics, 1)
	assertDiagnosticContains(t, result.Diagnostics[0], `duplicate workflow.GetVersion change ID "duplicate-literal"`)
	assertDiagnosticContains(t, result.Diagnostics[0], `first seen in package dupeliteral at dupeliteral.go:16:6`)
}

func TestDuplicateConstKey(t *testing.T) {
	result := runAnalyzer(
		t,
		"constkey",
		loadFixture(t, "constkey.go"),
		map[string]*types.Package{
			"go.temporal.io/sdk/workflow": mustWorkflowPackage(t),
		},
		nil,
	)

	assertDiagnosticCount(t, result.Diagnostics, 1)
	assertDiagnosticContains(t, result.Diagnostics[0], `duplicate workflow.GetVersion change ID "duplicate-const"`)
	assertDiagnosticContains(t, result.Diagnostics[0], `first seen in package constkey at constkey.go:18:6`)
}

func TestAllowlistedDuplicate(t *testing.T) {
	result := runAnalyzer(
		t,
		"allowlisted",
		loadFixture(t, "allowlisted.go"),
		map[string]*types.Package{
			"go.temporal.io/sdk/workflow": mustWorkflowPackage(t),
		},
		nil,
	)

	assertDiagnosticCount(t, result.Diagnostics, 0)
}

func TestDynamicKeyIgnored(t *testing.T) {
	result := runAnalyzer(
		t,
		"dynamic",
		loadFixture(t, "dynamic.go"),
		map[string]*types.Package{
			"go.temporal.io/sdk/workflow": mustWorkflowPackage(t),
		},
		nil,
	)

	assertDiagnosticCount(t, result.Diagnostics, 0)
}

func TestImportedPackageFacts(t *testing.T) {
	workflowPkg := mustWorkflowPackage(t)
	depResult := runAnalyzer(
		t,
		"crosspkgdep",
		loadFixture(t, "crosspkgdep.go"),
		map[string]*types.Package{
			"go.temporal.io/sdk/workflow": workflowPkg,
		},
		nil,
	)

	mainResult := runAnalyzer(
		t,
		"crosspkgmain",
		loadFixture(t, "crosspkgmain.go"),
		map[string]*types.Package{
			"crosspkgdep":                 depResult.Package,
			"go.temporal.io/sdk/workflow": workflowPkg,
		},
		map[string]*packageFact{
			"crosspkgdep": depResult.ExportedFact,
		},
	)

	assertDiagnosticCount(t, mainResult.Diagnostics, 1)
	assertDiagnosticContains(t, mainResult.Diagnostics[0], `duplicate workflow.GetVersion change ID "cross-package"`)
	assertDiagnosticContains(t, mainResult.Diagnostics[0], `first seen in package crosspkgdep at crosspkgdep.go:18:6`)
}

type testResult struct {
	Diagnostics  []analysis.Diagnostic
	ExportedFact *packageFact
	Package      *types.Package
}

func runAnalyzer(
	t *testing.T,
	importPath string,
	src string,
	imports map[string]*types.Package,
	importedFacts map[string]*packageFact,
) testResult {
	t.Helper()

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, importPath+".go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", importPath, err)
	}

	info := &types.Info{
		Defs:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Types:      map[ast.Expr]types.TypeAndValue{},
		Uses:       map[*ast.Ident]types.Object{},
	}

	pkg, err := (&types.Config{
		Importer: importer(imports),
	}).Check(importPath, fset, []*ast.File{file}, info)
	if err != nil {
		t.Fatalf("type-check %s: %v", importPath, err)
	}

	var diagnostics []analysis.Diagnostic
	var exportedFact *packageFact

	pass := &analysis.Pass{
		Analyzer:  Analyzer,
		Fset:      fset,
		Files:     []*ast.File{file},
		Pkg:       pkg,
		TypesInfo: info,
		Report: func(d analysis.Diagnostic) {
			diagnostics = append(diagnostics, d)
		},
		ImportPackageFact: func(pkg *types.Package, fact analysis.Fact) bool {
			storedFact, ok := importedFacts[pkg.Path()]
			if !ok || storedFact == nil {
				return false
			}
			typedFact, ok := fact.(*packageFact)
			if !ok {
				t.Fatalf("unexpected fact type %T", fact)
			}
			*typedFact = *storedFact
			return true
		},
		ExportPackageFact: func(fact analysis.Fact) {
			typedFact, ok := fact.(*packageFact)
			if !ok {
				t.Fatalf("unexpected fact type %T", fact)
			}
			exportedFact = clonePackageFact(typedFact)
		},
	}

	if _, err := Analyzer.Run(pass); err != nil {
		t.Fatalf("run analyzer for %s: %v", importPath, err)
	}

	return testResult{
		Diagnostics:  diagnostics,
		ExportedFact: exportedFact,
		Package:      pkg,
	}
}

func mustWorkflowPackage(t *testing.T) *types.Package {
	t.Helper()

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "workflow.go", `package workflow

type Context struct{}
type Version int

const DefaultVersion Version = -1

func GetVersion(ctx Context, changeID string, minSupported, maxSupported Version) Version {
	return 0
}
`, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse workflow stub: %v", err)
	}

	pkg, err := (&types.Config{}).Check("go.temporal.io/sdk/workflow", fset, []*ast.File{file}, &types.Info{
		Defs:  map[*ast.Ident]types.Object{},
		Types: map[ast.Expr]types.TypeAndValue{},
		Uses:  map[*ast.Ident]types.Object{},
	})
	if err != nil {
		t.Fatalf("type-check workflow stub: %v", err)
	}
	return pkg
}

func clonePackageFact(fact *packageFact) *packageFact {
	if fact == nil {
		return nil
	}

	cloned := &packageFact{
		Occurrences: make([]factOccurrence, len(fact.Occurrences)),
	}
	copy(cloned.Occurrences, fact.Occurrences)
	return cloned
}

func assertDiagnosticCount(t *testing.T, diagnostics []analysis.Diagnostic, want int) {
	t.Helper()
	if len(diagnostics) != want {
		t.Fatalf("got %d diagnostics, want %d: %#v", len(diagnostics), want, diagnostics)
	}
}

func assertDiagnosticContains(t *testing.T, diagnostic analysis.Diagnostic, want string) {
	t.Helper()
	if !strings.Contains(diagnostic.Message, want) {
		t.Fatalf("diagnostic %q does not contain %q", diagnostic.Message, want)
	}
}

func loadFixture(t *testing.T, name string) string {
	t.Helper()

	rf, err := runfiles.New()
	if err != nil {
		t.Fatalf("create runfiles resolver: %v", err)
	}

	path, err := rf.Rlocation(filepath.Join(
		"_main",
		"internal/temporalutil/analysis/passes/getversiondupes/testdata",
		name,
	))
	if err != nil {
		t.Fatalf("locate fixture %s: %v", name, err)
	}

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}

	return string(content)
}

type importer map[string]*types.Package

func (i importer) Import(path string) (*types.Package, error) {
	pkg, ok := i[path]
	if !ok {
		return nil, types.Error{Msg: "unexpected import: " + path}
	}
	return pkg, nil
}
