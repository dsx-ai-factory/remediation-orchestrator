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
	"go/constant"
	"go/token"
	"go/types"
	"sort"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/types/typeutil"
)

var Analyzer = &analysis.Analyzer{
	Name:      "getversiondupes",
	Doc:       "reports duplicate workflow.GetVersion change IDs",
	Run:       run,
	FactTypes: []analysis.Fact{&packageFact{}},
}

// These IDs are already reused in checked-in code, so keep them grandfathered
// until the call sites are consolidated or removed.
var allowlistedChangeIDs = map[string]struct{}{
	"ambient-feature-flags":                         {},
	"power_ops_feature_flag":                        {},
	"screentest_history_events_change":              {},
	"screentest_history_events_for_script_workflow": {},
	"screentest_persist_phase_checkpoints":          {},
	"screentest_persist_run_checkpoints":            {},
	"screentest_record_run":                         {},
	"script-workflow-def-blue-green-routing":        {},
	"slurm_ForceSyncBeforeGettingNodes":             {},
	"ssh_use_teleport_ff":                           {},
}

type packageFact struct {
	Occurrences []factOccurrence
}

func (*packageFact) AFact() {}

type factOccurrence struct {
	ChangeID    string
	PackagePath string
	Position    string
}

type occurrence struct {
	packagePath string
	position    string
	pos         token.Pos
}

func (o occurrence) fact(changeID string) factOccurrence {
	return factOccurrence{
		ChangeID:    changeID,
		PackagePath: o.packagePath,
		Position:    o.position,
	}
}

func run(pass *analysis.Pass) (interface{}, error) {
	seen := importedOccurrences(pass)
	localFirst := map[string]occurrence{}

	for _, file := range pass.Files {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}

			changeID, ok := workflowGetVersionChangeID(pass, call)
			if !ok {
				return true
			}
			if _, ok := allowlistedChangeIDs[changeID]; ok {
				return true
			}

			position := pass.Fset.Position(call.Pos())
			current := occurrence{
				packagePath: pass.Pkg.Path(),
				position:    position.String(),
				pos:         call.Pos(),
			}

			_, alreadyLocal := localFirst[changeID]
			if !alreadyLocal {
				localFirst[changeID] = current
			}

			if first, ok := seen[changeID]; ok {
				pass.Reportf(call.Pos(),
					"duplicate workflow.GetVersion change ID %q; first seen in package %s at %s",
					changeID,
					first.packagePath,
					first.position,
				)
				if !alreadyLocal {
					seen[changeID] = current
				}
				return true
			}

			seen[changeID] = current
			return true
		})
	}

	exportLocalFacts(pass, localFirst)
	return nil, nil
}

func importedOccurrences(pass *analysis.Pass) map[string]occurrence {
	imports := append([]*types.Package(nil), pass.Pkg.Imports()...)
	sort.Slice(imports, func(i, j int) bool {
		return imports[i].Path() < imports[j].Path()
	})

	seen := map[string]occurrence{}
	for _, pkg := range imports {
		var fact packageFact
		if !pass.ImportPackageFact(pkg, &fact) {
			continue
		}
		for _, occ := range fact.Occurrences {
			if _, ok := allowlistedChangeIDs[occ.ChangeID]; ok {
				continue
			}
			if _, ok := seen[occ.ChangeID]; ok {
				continue
			}
			seen[occ.ChangeID] = occurrence{
				packagePath: occ.PackagePath,
				position:    occ.Position,
			}
		}
	}

	return seen
}

func exportLocalFacts(pass *analysis.Pass, localFirst map[string]occurrence) {
	if len(localFirst) == 0 {
		return
	}

	changeIDs := make([]string, 0, len(localFirst))
	for changeID := range localFirst {
		changeIDs = append(changeIDs, changeID)
	}
	sort.Strings(changeIDs)

	fact := &packageFact{
		Occurrences: make([]factOccurrence, 0, len(changeIDs)),
	}
	for _, changeID := range changeIDs {
		fact.Occurrences = append(fact.Occurrences, localFirst[changeID].fact(changeID))
	}

	pass.ExportPackageFact(fact)
}

func workflowGetVersionChangeID(pass *analysis.Pass, call *ast.CallExpr) (string, bool) {
	if len(call.Args) < 2 {
		return "", false
	}

	callee, _ := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
	if callee == nil || callee.Pkg() == nil {
		return "", false
	}
	if callee.Pkg().Path() != "go.temporal.io/sdk/workflow" || callee.Name() != "GetVersion" {
		return "", false
	}

	return stringConstant(pass, call.Args[1])
}

func stringConstant(pass *analysis.Pass, expr ast.Expr) (string, bool) {
	tv, ok := pass.TypesInfo.Types[expr]
	if !ok || tv.Value == nil || tv.Value.Kind() != constant.String {
		return "", false
	}
	return constant.StringVal(tv.Value), true
}
