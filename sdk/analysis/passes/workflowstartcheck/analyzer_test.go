// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package workflowstartcheck_test

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/analysis/passes/workflowstartcheck"
)

func TestReportsRawWorkflowStarts(t *testing.T) {
	diagnostics := runAnalyzer(t, "github.com/dsx-ai-factory/remediation-orchestrator/modules/example", "example.go", `
package example

import (
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"
)

func start(c client.Client) {
	c.ExecuteWorkflow()
	c.SignalWithStartWorkflow()
	c.UpdateWithStartWorkflow()
	c.NewWithStartWorkflowOperation()
	workflow.ExecuteChildWorkflow()
	_ = &client.ScheduleWorkflowAction{}
}
`)

	assertDiagnosticOperations(t, diagnostics,
		"client.ExecuteWorkflow",
		"client.SignalWithStartWorkflow",
		"client.UpdateWithStartWorkflow",
		"client.NewWithStartWorkflowOperation",
		"workflow.ExecuteChildWorkflow",
		"client.ScheduleWorkflowAction",
	)
}

func TestDoesNotMatchLookalikes(t *testing.T) {
	diagnostics := runAnalyzer(t, "github.com/dsx-ai-factory/remediation-orchestrator/modules/example", "example.go", `
package example

type Client interface {
	ExecuteWorkflow()
	SignalWithStartWorkflow()
}

func start(c Client) {
	c.ExecuteWorkflow()
	c.SignalWithStartWorkflow()
}
`)
	if len(diagnostics) != 0 {
		t.Fatalf("got unexpected diagnostics: %v", diagnostics)
	}
}

func TestReportsTemporalClientCompatibilityInterface(t *testing.T) {
	diagnostics := runAnalyzer(t, "github.com/dsx-ai-factory/remediation-orchestrator/modules/example", "example.go", `
package example

import "go.temporal.io/sdk/client"

type workflowClient interface {
	ExecuteWorkflow(any, client.StartWorkflowOptions)
}

func start(ctx any, c workflowClient, options client.StartWorkflowOptions) {
	c.ExecuteWorkflow(ctx, options)
}
`)
	assertDiagnosticOperations(t, diagnostics, "client.ExecuteWorkflow")
}

func TestReportsTemporalMethodValues(t *testing.T) {
	diagnostics := runAnalyzer(t, "github.com/dsx-ai-factory/remediation-orchestrator/modules/example", "example.go", `
package example

import (
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"
)

func start(c client.Client) {
	startWorkflow := c.ExecuteWorkflow
	startWorkflow()
	startChild := workflow.ExecuteChildWorkflow
	startChild()
}
`)
	assertDiagnosticOperations(t, diagnostics,
		"client.ExecuteWorkflow",
		"workflow.ExecuteChildWorkflow",
	)
}

func TestReportsRawScheduleCreationAndUpdate(t *testing.T) {
	diagnostics := runAnalyzer(t, "github.com/dsx-ai-factory/remediation-orchestrator/modules/example", "example.go", `
package example

import "go.temporal.io/sdk/client"

func updateSchedules(ctx any, scheduleClient client.ScheduleClient, handle client.ScheduleHandle) {
	scheduleClient.Create(ctx, client.ScheduleOptions{})
	handle.Update(ctx, client.ScheduleUpdateOptions{})
}
`)
	assertDiagnosticOperations(t, diagnostics,
		"client.ScheduleClient.Create",
		"client.ScheduleHandle.Update",
	)
}

func TestReportsTemporalScheduleCompatibilityInterfaces(t *testing.T) {
	diagnostics := runAnalyzer(t, "github.com/dsx-ai-factory/remediation-orchestrator/modules/example", "example.go", `
package example

import "go.temporal.io/sdk/client"

type scheduleCreator interface {
	Create(any, client.ScheduleOptions)
}

type scheduleUpdater interface {
	Update(any, client.ScheduleUpdateOptions)
}

func updateSchedules(ctx any, creator scheduleCreator, updater scheduleUpdater) {
	create := creator.Create
	create(ctx, client.ScheduleOptions{})
	update := updater.Update
	update(ctx, client.ScheduleUpdateOptions{})
}
`)
	assertDiagnosticOperations(t, diagnostics,
		"client.ScheduleClient.Create",
		"client.ScheduleHandle.Update",
	)
}

func TestDoesNotMatchScheduleLookalikes(t *testing.T) {
	diagnostics := runAnalyzer(t, "github.com/dsx-ai-factory/remediation-orchestrator/modules/example", "example.go", `
package example

type scheduleCreator interface {
	Create(any, string)
}

type scheduleUpdater interface {
	Update(any, string)
}

func updateSchedules(ctx any, creator scheduleCreator, updater scheduleUpdater) {
	creator.Create(ctx, "create")
	updater.Update(ctx, "update")
}
`)
	if len(diagnostics) != 0 {
		t.Fatalf("got unexpected diagnostics: %v", diagnostics)
	}
}

func TestAllowsPureScheduleTemplates(t *testing.T) {
	diagnostics := runAnalyzer(t, "github.com/dsx-ai-factory/remediation-orchestrator/modules/example", "example.go", `
package example

import "go.temporal.io/sdk/client"

func ScheduleSpecs() []client.ScheduleOptions {
	return []client.ScheduleOptions{{Action: &client.ScheduleWorkflowAction{}}}
}
`)
	if len(diagnostics) != 0 {
		t.Fatalf("got unexpected diagnostics: %v", diagnostics)
	}
}

func TestAllowsScheduleActionsInsideBoundaryRequest(t *testing.T) {
	diagnostics := runAnalyzer(t, "github.com/dsx-ai-factory/remediation-orchestrator/modules/example", "example.go", `
package example

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
	"go.temporal.io/sdk/client"
)

func schedule() {
	_ = workflowexec.TenantScheduleRequest{
		Options: client.ScheduleOptions{Action: &client.ScheduleWorkflowAction{}},
	}
	_ = workflowexec.GlobalScheduleRequest{
		Options: client.ScheduleOptions{Action: &client.ScheduleWorkflowAction{}},
	}
}
`)
	if len(diagnostics) != 0 {
		t.Fatalf("got unexpected diagnostics: %v", diagnostics)
	}
}

func TestExemptsExecutionBoundaryPackage(t *testing.T) {
	diagnostics := runAnalyzer(t, "github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec", "boundary.go", `
package boundary

import "go.temporal.io/sdk/client"

func start(ctx any, c client.Client, scheduleClient client.ScheduleClient, handle client.ScheduleHandle) {
	c.ExecuteWorkflow()
	scheduleClient.Create(ctx, client.ScheduleOptions{})
	handle.Update(ctx, client.ScheduleUpdateOptions{})
}
`)
	if len(diagnostics) != 0 {
		t.Fatalf("got unexpected diagnostics: %v", diagnostics)
	}
}

func TestExemptsTestFiles(t *testing.T) {
	diagnostics := runAnalyzer(t, "github.com/dsx-ai-factory/remediation-orchestrator/modules/example", "example_test.go", `
package example

import "go.temporal.io/sdk/client"

func start(c client.Client) {
	c.ExecuteWorkflow()
}
`)
	if len(diagnostics) != 0 {
		t.Fatalf("got unexpected diagnostics: %v", diagnostics)
	}
}

func TestTestOnlyVariantDoesNotReportStaleLegacyAllowance(t *testing.T) {
	diagnostics := runAnalyzer(t, "github.com/dsx-ai-factory/remediation-orchestrator/sdk/indexer", "http_test.go", `
package indexer

func TestHelper() {}
`)
	if len(diagnostics) != 0 {
		t.Fatalf("got unexpected diagnostics: %v", diagnostics)
	}
}

func assertDiagnosticOperations(t *testing.T, diagnostics []analysis.Diagnostic, operations ...string) {
	t.Helper()
	if len(diagnostics) != len(operations) {
		t.Fatalf("got %d diagnostics, want %d: %v", len(diagnostics), len(operations), diagnostics)
	}
	for _, operation := range operations {
		found := false
		for _, diagnostic := range diagnostics {
			if strings.Contains(diagnostic.Message, "raw "+operation+" ") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing diagnostic for %s: %v", operation, diagnostics)
		}
	}
}

func runAnalyzer(t *testing.T, packagePath, filename, source string) []analysis.Diagnostic {
	t.Helper()
	fileSet := token.NewFileSet()
	file, err := parser.ParseFile(fileSet, filename, source, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}

	info := &types.Info{
		Types:      make(map[ast.Expr]types.TypeAndValue),
		Defs:       make(map[*ast.Ident]types.Object),
		Uses:       make(map[*ast.Ident]types.Object),
		Selections: make(map[*ast.SelectorExpr]*types.Selection),
	}
	temporalClientPackage := fakeTemporalClientPackage()
	configuration := &types.Config{Importer: &overlayImporter{
		base: importer.Default(),
		overlay: map[string]*types.Package{
			"go.temporal.io/sdk/client":                                           temporalClientPackage,
			"go.temporal.io/sdk/workflow":                                         fakeTemporalWorkflowPackage(),
			"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec": fakeWorkflowExecPackage(temporalClientPackage),
		},
	}}
	checkedPackage, err := configuration.Check(packagePath, fileSet, []*ast.File{file}, info)
	if err != nil {
		t.Fatal(err)
	}

	var diagnostics []analysis.Diagnostic
	pass := &analysis.Pass{
		Analyzer:   workflowstartcheck.Analyzer,
		Fset:       fileSet,
		Files:      []*ast.File{file},
		Pkg:        checkedPackage,
		TypesInfo:  info,
		TypesSizes: types.SizesFor("gc", "amd64"),
		Report: func(diagnostic analysis.Diagnostic) {
			diagnostics = append(diagnostics, diagnostic)
		},
	}
	if _, err := workflowstartcheck.Analyzer.Run(pass); err != nil {
		t.Fatal(err)
	}
	return diagnostics
}

type overlayImporter struct {
	base    types.Importer
	overlay map[string]*types.Package
}

func (i *overlayImporter) Import(path string) (*types.Package, error) {
	if importedPackage, ok := i.overlay[path]; ok {
		return importedPackage, nil
	}
	return i.base.Import(path)
}

func fakeTemporalClientPackage() *types.Package {
	clientPackage := types.NewPackage("go.temporal.io/sdk/client", "client")
	methods := make([]*types.Func, 0, 4)
	for _, name := range []string{"ExecuteWorkflow", "SignalWithStartWorkflow", "UpdateWithStartWorkflow", "NewWithStartWorkflowOperation"} {
		methods = append(methods, types.NewFunc(
			token.NoPos,
			clientPackage,
			name,
			types.NewSignatureType(nil, nil, nil, nil, nil, false),
		))
	}
	clientInterface := types.NewInterfaceType(methods, nil)
	clientInterface.Complete()
	clientType := types.NewNamed(types.NewTypeName(token.NoPos, clientPackage, "Client", nil), clientInterface, nil)
	clientPackage.Scope().Insert(clientType.Obj())

	scheduleUnderlying := types.NewStruct(nil, nil)
	scheduleType := types.NewNamed(types.NewTypeName(token.NoPos, clientPackage, "ScheduleWorkflowAction", nil), scheduleUnderlying, nil)
	clientPackage.Scope().Insert(scheduleType.Obj())
	anyType := types.NewInterfaceType(nil, nil)
	anyType.Complete()
	scheduleOptionsUnderlying := types.NewStruct(
		[]*types.Var{types.NewField(token.NoPos, clientPackage, "Action", anyType, false)},
		[]string{""},
	)
	scheduleOptionsType := types.NewNamed(types.NewTypeName(token.NoPos, clientPackage, "ScheduleOptions", nil), scheduleOptionsUnderlying, nil)
	clientPackage.Scope().Insert(scheduleOptionsType.Obj())

	scheduleUpdateOptionsType := types.NewNamed(
		types.NewTypeName(token.NoPos, clientPackage, "ScheduleUpdateOptions", nil),
		types.NewStruct(nil, nil),
		nil,
	)
	clientPackage.Scope().Insert(scheduleUpdateOptionsType.Obj())

	for _, scheduleTypeSpec := range []struct {
		name        string
		method      string
		optionsType types.Type
	}{
		{name: "ScheduleClient", method: "Create", optionsType: scheduleOptionsType},
		{name: "ScheduleHandle", method: "Update", optionsType: scheduleUpdateOptionsType},
	} {
		method := types.NewFunc(
			token.NoPos,
			clientPackage,
			scheduleTypeSpec.method,
			types.NewSignatureType(nil, nil, nil, types.NewTuple(
				types.NewVar(token.NoPos, clientPackage, "ctx", anyType),
				types.NewVar(token.NoPos, clientPackage, "options", scheduleTypeSpec.optionsType),
			), nil, false),
		)
		iface := types.NewInterfaceType([]*types.Func{method}, nil)
		iface.Complete()
		named := types.NewNamed(types.NewTypeName(token.NoPos, clientPackage, scheduleTypeSpec.name, nil), iface, nil)
		clientPackage.Scope().Insert(named.Obj())
	}
	startOptionsType := types.NewNamed(
		types.NewTypeName(token.NoPos, clientPackage, "StartWorkflowOptions", nil),
		types.NewStruct(nil, nil),
		nil,
	)
	clientPackage.Scope().Insert(startOptionsType.Obj())

	clientPackage.MarkComplete()
	return clientPackage
}

func fakeTemporalWorkflowPackage() *types.Package {
	workflowPackage := types.NewPackage("go.temporal.io/sdk/workflow", "workflow")
	executeChild := types.NewFunc(
		token.NoPos,
		workflowPackage,
		"ExecuteChildWorkflow",
		types.NewSignatureType(nil, nil, nil, nil, nil, false),
	)
	workflowPackage.Scope().Insert(executeChild)
	workflowPackage.MarkComplete()
	return workflowPackage
}

func fakeWorkflowExecPackage(clientPackage *types.Package) *types.Package {
	boundaryPackage := types.NewPackage("github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec", "workflowexec")
	scheduleOptions := clientPackage.Scope().Lookup("ScheduleOptions").Type()
	requestUnderlying := types.NewStruct(
		[]*types.Var{types.NewField(token.NoPos, boundaryPackage, "Options", scheduleOptions, false)},
		[]string{""},
	)
	for _, name := range []string{"TenantScheduleRequest", "GlobalScheduleRequest"} {
		requestType := types.NewNamed(
			types.NewTypeName(token.NoPos, boundaryPackage, name, nil),
			requestUnderlying,
			nil,
		)
		boundaryPackage.Scope().Insert(requestType.Obj())
	}
	boundaryPackage.MarkComplete()
	return boundaryPackage
}
