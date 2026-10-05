// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package gazelle_plugin implements a Gazelle plugin that automatically generates
// maestro_host_binary targets for go_library targets that export NewBinary() function.
package gazelle_plugin

import (
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"

	"github.com/bazelbuild/bazel-gazelle/config"
	"github.com/bazelbuild/bazel-gazelle/label"
	"github.com/bazelbuild/bazel-gazelle/language"
	"github.com/bazelbuild/bazel-gazelle/repo"
	"github.com/bazelbuild/bazel-gazelle/resolve"
	"github.com/bazelbuild/bazel-gazelle/rule"
)

const (
	languageName = "maestro_binary_runner"
	runnerLoad   = "//internal/artifacts:defs.bzl"
)

// Populated by x_defs at build time
var binarySuffix string

func NewLanguage() language.Language {
	return &binaryRunnerLang{}
}

type binaryRunnerLang struct{}

func (b *binaryRunnerLang) Name() string { return languageName }

func (b *binaryRunnerLang) Kinds() map[string]rule.KindInfo {
	return map[string]rule.KindInfo{
		"maestro_host_binary": {},
	}
}

func (b *binaryRunnerLang) Loads() []rule.LoadInfo {
	return []rule.LoadInfo{
		{
			Name:    runnerLoad,
			Symbols: []string{"maestro_host_binary"},
		},
	}
}

func (b *binaryRunnerLang) RegisterFlags(fs *flag.FlagSet, cmd string, c *config.Config) {}

func (b *binaryRunnerLang) CheckFlags(fs *flag.FlagSet, c *config.Config) error {
	return nil
}

func (b *binaryRunnerLang) KnownDirectives() []string {
	return nil
}

func (b *binaryRunnerLang) Configure(c *config.Config, rel string, f *rule.File) {}

func (b *binaryRunnerLang) GenerateRules(args language.GenerateArgs) language.GenerateResult {
	var gen []*rule.Rule
	var imports []interface{}

	// Look for .go files with NewBinary function
	if hasNewBinaryFunction(args.Dir, args.RegularFiles) {
		// Find the go_library rule for this package
		var libName string
		for _, r := range args.OtherGen {
			if r.Kind() == "go_library" {
				libName = r.Name()
				break
			}
		}

		if libName != "" {
			r := rule.NewRule("maestro_host_binary", libName+binarySuffix)
			r.SetAttr("library", ":"+libName)
			gen = append(gen, r)
			// Return empty imports for this rule
			imports = append(imports, nil)
		}
	}

	return language.GenerateResult{
		Gen:     gen,
		Imports: imports,
	}
}

func (b *binaryRunnerLang) Fix(c *config.Config, f *rule.File) {}

func (b *binaryRunnerLang) Imports(c *config.Config, r *rule.Rule, f *rule.File) []resolve.ImportSpec {
	return nil
}

func (b *binaryRunnerLang) Embeds(r *rule.Rule, from label.Label) []label.Label {
	return nil
}

func (b *binaryRunnerLang) Resolve(c *config.Config, ix *resolve.RuleIndex, rc *repo.RemoteCache, r *rule.Rule, imports interface{}, from label.Label) {
}

// hasNewBinaryFunction checks if any Go files in the directory:
// 1. Import github.com/dsx-ai-factory/remediation-orchestrator/internal/artifacts/runner
// 2. Export NewBinary function
func hasNewBinaryFunction(dir string, files []string) bool {
	fset := token.NewFileSet()

	for _, filename := range files {
		if filepath.Ext(filename) != ".go" {
			continue
		}

		fullPath := filepath.Join(dir, filename)
		f, err := parser.ParseFile(fset, fullPath, nil, 0)
		if err != nil {
			continue
		}

		// Check if file imports runner package
		importsRunner := false
		for _, imp := range f.Imports {
			if imp.Path.Value == `"github.com/dsx-ai-factory/remediation-orchestrator/internal/artifacts/runner"` {
				importsRunner = true
				break
			}
		}

		if !importsRunner {
			continue
		}

		// Check if file exports NewBinary function
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}

			if fn.Name.IsExported() && fn.Name.Name == "NewBinary" {
				return true
			}
		}
	}

	return false
}
