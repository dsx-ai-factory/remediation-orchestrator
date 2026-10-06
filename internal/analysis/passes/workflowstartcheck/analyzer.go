// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package workflowstartcheck prevents Temporal workflows from being started
// outside Remediation Orchestrator's tenant-aware or explicitly global execution boundaries.
package workflowstartcheck

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/tools/go/analysis"
)

const workflowExecPackage = "github.com/dsx-ai-factory/remediation-orchestrator/internal/workflowexec"

// Analyzer reports Temporal workflow starts which bypass Remediation Orchestrator's execution
// boundaries.
var Analyzer = &analysis.Analyzer{
	Name: "workflowstartcheck",
	Doc:  "requires Temporal workflow starts to use tenant or global execution boundaries",
	Run:  run,
}

type allowanceKey struct {
	Package   string
	File      string
	Function  string
	Operation string
}

func (k allowanceKey) String() string {
	return strings.Join([]string{k.Package, k.File, k.Function, k.Operation}, "|")
}

// legacyAllowances is an exact, count-based migration baseline. A new call in
// an allowed function still fails, and removing a call makes its allowance
// stale so this list can only shrink.
var legacyAllowances = map[allowanceKey]int{}

func allowance(packageSuffix, file, function, operation string) allowanceKey {
	return allowanceKey{
		Package:   "github.com/dsx-ai-factory/remediation-orchestrator/" + packageSuffix,
		File:      file,
		Function:  function,
		Operation: operation,
	}
}

type occurrence struct {
	key allowanceKey
	pos token.Pos
}

func run(pass *analysis.Pass) (any, error) {
	if pass.Pkg.Path() == workflowExecPackage {
		return nil, nil
	}
	if strings.HasPrefix(pass.Pkg.Path(), "github.com/dsx-ai-factory/remediation-orchestrator/integration") ||
		strings.HasPrefix(pass.Pkg.Path(), "github.com/dsx-ai-factory/remediation-orchestrator/ui-test") {
		return nil, nil
	}

	var occurrences []occurrence
	hasProductionFiles := false
	for _, file := range pass.Files {
		fileName := filepath.Base(pass.Fset.PositionFor(file.Pos(), false).Filename)
		if strings.HasSuffix(fileName, "_test.go") {
			continue
		}
		hasProductionFiles = true
		collectFile(pass, file, fileName, &occurrences)
	}

	observed := make(map[allowanceKey]int)
	for _, occurrence := range occurrences {
		observed[occurrence.key]++
		if observed[occurrence.key] <= legacyAllowances[occurrence.key] {
			continue
		}
		pass.Reportf(
			occurrence.pos,
			"raw %s bypasses the tenant/global workflow execution boundary (allowance key %q)",
			occurrence.key.Operation,
			occurrence.key.String(),
		)
	}

	var stale []allowanceKey
	if hasProductionFiles {
		for key, allowed := range legacyAllowances {
			if key.Package == pass.Pkg.Path() && observed[key] < allowed {
				stale = append(stale, key)
			}
		}
	}
	sort.Slice(stale, func(i, j int) bool { return stale[i].String() < stale[j].String() })
	for _, key := range stale {
		pass.Reportf(
			pass.Files[0].Pos(),
			"stale workflow start allowance %q: allowed %d, found %d; reduce the migration baseline",
			key.String(),
			legacyAllowances[key],
			observed[key],
		)
	}

	return nil, nil
}

func collectFile(pass *analysis.Pass, file *ast.File, fileName string, occurrences *[]occurrence) {
	for _, declaration := range file.Decls {
		function, ok := declaration.(*ast.FuncDecl)
		if !ok || function.Body == nil {
			continue
		}
		collectNode(pass, function.Body, allowanceKey{
			Package:  pass.Pkg.Path(),
			File:     fileName,
			Function: functionName(function),
		}, isScheduleTemplateFunction(pass, function), occurrences)
	}

	// Package-level schedule actions are unusual but remain an execution path.
	for _, declaration := range file.Decls {
		general, ok := declaration.(*ast.GenDecl)
		if !ok {
			continue
		}
		collectNode(pass, general, allowanceKey{
			Package:  pass.Pkg.Path(),
			File:     fileName,
			Function: "<package>",
		}, false, occurrences)
	}
}

func collectNode(pass *analysis.Pass, node ast.Node, key allowanceKey, scheduleTemplate bool, occurrences *[]occurrence) {
	var ancestors []ast.Node
	ast.Inspect(node, func(node ast.Node) bool {
		if node == nil {
			ancestors = ancestors[:len(ancestors)-1]
			return true
		}
		switch expression := node.(type) {
		case *ast.SelectorExpr:
			if operation := selectorOperation(pass, expression); operation != "" {
				callKey := key
				callKey.Operation = operation
				*occurrences = append(*occurrences, occurrence{key: callKey, pos: expression.Pos()})
			}
		case *ast.CompositeLit:
			if !scheduleTemplate && !insideBoundaryScheduleRequest(pass, ancestors) && isScheduleWorkflowAction(pass.TypesInfo.TypeOf(expression.Type)) {
				literalKey := key
				literalKey.Operation = "client.ScheduleWorkflowAction"
				*occurrences = append(*occurrences, occurrence{key: literalKey, pos: expression.Pos()})
			}
		}
		ancestors = append(ancestors, node)
		return true
	})
}

func insideBoundaryScheduleRequest(pass *analysis.Pass, ancestors []ast.Node) bool {
	for i := len(ancestors) - 1; i >= 0; i-- {
		literal, ok := ancestors[i].(*ast.CompositeLit)
		if !ok {
			continue
		}
		typeName := extractTypeName(pass.TypesInfo.TypeOf(literal.Type))
		if typeName == nil || typeName.Pkg() == nil || typeName.Pkg().Path() != workflowExecPackage {
			continue
		}
		if typeName.Name() == "TenantScheduleRequest" || typeName.Name() == "GlobalScheduleRequest" {
			return true
		}
	}
	return false
}

func isScheduleTemplateFunction(pass *analysis.Pass, function *ast.FuncDecl) bool {
	object, ok := pass.TypesInfo.Defs[function.Name].(*types.Func)
	if !ok {
		return false
	}
	signature, ok := object.Type().(*types.Signature)
	if !ok {
		return false
	}
	for i := range signature.Results().Len() {
		resultType := signature.Results().At(i).Type()
		if slice, ok := resultType.(*types.Slice); ok {
			resultType = slice.Elem()
		}
		typeName := extractTypeName(resultType)
		if typeName != nil && typeName.Pkg() != nil && typeName.Name() == "ScheduleOptions" &&
			(typeName.Pkg().Path() == "go.temporal.io/sdk/client" || typeName.Pkg().Path() == "go.temporal.io/sdk/internal") {
			return true
		}
	}
	return false
}

func functionName(function *ast.FuncDecl) string {
	if function.Recv == nil || len(function.Recv.List) == 0 {
		return function.Name.Name
	}
	receiver := types.ExprString(function.Recv.List[0].Type)
	return fmt.Sprintf("(%s).%s", receiver, function.Name.Name)
}

func selectorOperation(pass *analysis.Pass, selector *ast.SelectorExpr) string {
	if function, ok := pass.TypesInfo.Uses[selector.Sel].(*types.Func); ok && function.Pkg() != nil {
		if function.Pkg().Path() == "go.temporal.io/sdk/workflow" && function.Name() == "ExecuteChildWorkflow" {
			return "workflow.ExecuteChildWorkflow"
		}
	}

	selection := pass.TypesInfo.Selections[selector]
	if selection == nil {
		return ""
	}
	methodName := selection.Obj().Name()
	receiver := extractTypeName(selection.Recv())
	if receiver != nil && receiver.Pkg() != nil {
		if methodName == "Create" && isTemporalScheduleType(receiver, "ScheduleClient") {
			return "client.ScheduleClient.Create"
		}
		if methodName == "Update" && isTemporalScheduleType(receiver, "ScheduleHandle") {
			return "client.ScheduleHandle.Update"
		}
	}
	if operation := temporalScheduleOperation(methodName, selection.Obj().Type()); operation != "" {
		return operation
	}
	switch methodName {
	case "ExecuteWorkflow", "SignalWithStartWorkflow", "UpdateWithStartWorkflow", "NewWithStartWorkflowOperation":
		if receiver != nil && receiver.Pkg() != nil && isTemporalClient(receiver) {
			return "client." + methodName
		}
		if isTemporalStartSignature(methodName, selection.Obj().Type()) {
			return "client." + methodName
		}
	}
	return ""
}

func temporalScheduleOperation(methodName string, typ types.Type) string {
	signature, ok := typ.(*types.Signature)
	if !ok || signature.Params().Len() <= 1 {
		return ""
	}
	optionsName, operation := "", ""
	switch methodName {
	case "Create":
		optionsName = "ScheduleOptions"
		operation = "client.ScheduleClient.Create"
	case "Update":
		optionsName = "ScheduleUpdateOptions"
		operation = "client.ScheduleHandle.Update"
	default:
		return ""
	}
	optionsType := extractTypeName(signature.Params().At(1).Type())
	if optionsType == nil || optionsType.Pkg() == nil || optionsType.Name() != optionsName {
		return ""
	}
	if optionsType.Pkg().Path() != "go.temporal.io/sdk/client" && optionsType.Pkg().Path() != "go.temporal.io/sdk/internal" {
		return ""
	}
	return operation
}

func isTemporalScheduleType(receiver *types.TypeName, name string) bool {
	if receiver.Name() != name {
		return false
	}
	return receiver.Pkg().Path() == "go.temporal.io/sdk/client" || receiver.Pkg().Path() == "go.temporal.io/sdk/internal"
}

func isTemporalStartSignature(methodName string, typ types.Type) bool {
	signature, ok := typ.(*types.Signature)
	if !ok {
		return false
	}
	parameterIndex := -1
	optionsName := "StartWorkflowOptions"
	switch methodName {
	case "ExecuteWorkflow":
		parameterIndex = 1
	case "SignalWithStartWorkflow":
		parameterIndex = 4
	case "UpdateWithStartWorkflow":
		parameterIndex = 1
		optionsName = "UpdateWithStartWorkflowOptions"
	case "NewWithStartWorkflowOperation":
		parameterIndex = 0
	}
	if parameterIndex < 0 || signature.Params().Len() <= parameterIndex {
		return false
	}
	optionsType := extractTypeName(signature.Params().At(parameterIndex).Type())
	if optionsType == nil || optionsType.Pkg() == nil || optionsType.Name() != optionsName {
		return false
	}
	return optionsType.Pkg().Path() == "go.temporal.io/sdk/client" || optionsType.Pkg().Path() == "go.temporal.io/sdk/internal"
}

func isTemporalClient(receiver *types.TypeName) bool {
	if receiver.Name() != "Client" && receiver.Name() != "WorkflowClient" {
		return false
	}
	return receiver.Pkg().Path() == "go.temporal.io/sdk/client" || receiver.Pkg().Path() == "go.temporal.io/sdk/internal"
}

func isScheduleWorkflowAction(typ types.Type) bool {
	typeName := extractTypeName(typ)
	if typeName == nil || typeName.Pkg() == nil || typeName.Name() != "ScheduleWorkflowAction" {
		return false
	}
	return typeName.Pkg().Path() == "go.temporal.io/sdk/client" || typeName.Pkg().Path() == "go.temporal.io/sdk/internal"
}

func extractTypeName(typ types.Type) *types.TypeName {
	switch value := typ.(type) {
	case *types.Named:
		return value.Obj()
	case *types.Alias:
		return value.Obj()
	case *types.Pointer:
		return extractTypeName(value.Elem())
	default:
		return nil
	}
}
