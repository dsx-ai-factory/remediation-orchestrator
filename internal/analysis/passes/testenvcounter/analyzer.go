// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package testenvcounter

import (
	"go/ast"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
)

const maxNewTestEnvironmentCalls = 20

var Analyzer = &analysis.Analyzer{
	Name:     "testenvcounter",
	Doc:      "reports files that exceed the maximum number of NewTestEnvironment calls",
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run:      run,
}

func run(pass *analysis.Pass) (interface{}, error) {
	insp := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)

	counts := map[string]int{}

	insp.Preorder([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node) {
		call := n.(*ast.CallExpr)

		var name string
		switch fn := call.Fun.(type) {
		case *ast.Ident:
			name = fn.Name
		case *ast.SelectorExpr:
			name = fn.Sel.Name
		}

		if name == "NewTestEnvironment" {
			file := pass.Fset.Position(call.Pos()).Filename
			counts[file]++
		}
	})

	if len(pass.Files) == 0 {
		return nil, nil
	}

	for file, count := range counts {
		if count > maxNewTestEnvironmentCalls {
			pass.Reportf(pass.Files[0].Pos(),
				"%s has %d NewTestEnvironment calls (max %d); use AddScript/AddScriptsBatch with subtests to share environments",
				file, count, maxNewTestEnvironmentCalls)
		}
	}

	return nil, nil
}
