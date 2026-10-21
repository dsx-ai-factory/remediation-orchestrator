// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ruleguard

import (
	"bytes"
	"embed"
	"fmt"
	"go/build"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"golang.org/x/tools/go/analysis"

	"github.com/quasilyte/go-ruleguard/ruleguard"
)

//go:embed gorules/*.go
var rulesFS embed.FS

//go:embed third_party/dsl
var vendoredDSLFS embed.FS

// Analyzer runs custom ruleguard-based linting rules embedded from gorules/.
var Analyzer = &analysis.Analyzer{
	Name: "ruleguard",
	Doc:  "runs custom ruleguard-based linting rules",
	Run:  run,
}

var (
	engineOnce      sync.Once
	engine          *ruleguard.Engine
	engineErr       error
	runnerStatePool sync.Pool
)

const (
	vendorSentinel  = "/_ruleguard_vendor"
	dslImportPrefix = vendorSentinel + "/src/github.com/quasilyte/go-ruleguard/dsl"
)

// vendoredDSLPath maps an OS path under the sentinel GOPATH to an embedded FS
// path. It returns ("", false) if the path doesn't fall under the vendored dsl
// import prefix.
func vendoredDSLPath(osPath string) (string, bool) {
	if !strings.HasPrefix(osPath, dslImportPrefix) {
		return "", false
	}
	rest := osPath[len(dslImportPrefix):]
	if rest == "" {
		return "third_party/dsl", true
	}
	if rest[0] != '/' {
		return "", false
	}
	return "third_party/dsl" + rest, true
}

// dslBuildContext returns a build.Context whose GOPATH points at a sentinel
// directory. IsDir, ReadDir, and OpenFile are overridden so that any lookup
// under the github.com/quasilyte/go-ruleguard/dsl import path is served from
// the embedded third_party/dsl tree. All other paths fall through to the real
// filesystem, which lets the standard library (under GOROOT) resolve normally.
func dslBuildContext() *build.Context {
	ctx := build.Default
	ctx.GOROOT = runtime.GOROOT()
	ctx.GOPATH = vendorSentinel

	ctx.IsDir = func(path string) bool {
		if embedPath, ok := vendoredDSLPath(path); ok {
			info, err := fs.Stat(vendoredDSLFS, embedPath)
			return err == nil && info.IsDir()
		}
		fi, err := os.Stat(path)
		return err == nil && fi.IsDir()
	}

	ctx.ReadDir = func(dir string) ([]fs.FileInfo, error) {
		if embedPath, ok := vendoredDSLPath(dir); ok {
			entries, err := fs.ReadDir(vendoredDSLFS, embedPath)
			if err != nil {
				return nil, err
			}
			return dirEntriesToFileInfos(entries)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		return dirEntriesToFileInfos(entries)
	}

	ctx.OpenFile = func(path string) (io.ReadCloser, error) {
		if embedPath, ok := vendoredDSLPath(path); ok {
			return vendoredDSLFS.Open(embedPath)
		}
		return os.Open(path)
	}

	return &ctx
}

func dirEntriesToFileInfos(entries []fs.DirEntry) ([]fs.FileInfo, error) {
	infos := make([]fs.FileInfo, 0, len(entries))
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			return nil, err
		}
		infos = append(infos, info)
	}
	return infos, nil
}

func initEngine() {
	e := ruleguard.NewEngine()
	e.BuildContext = dslBuildContext()

	ctx := &ruleguard.LoadContext{
		Fset: token.NewFileSet(),
	}

	entries, err := fs.ReadDir(rulesFS, "gorules")
	if err != nil {
		engineErr = fmt.Errorf("read embedded gorules: %w", err)
		return
	}

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		path := "gorules/" + entry.Name()
		data, err := rulesFS.ReadFile(path)
		if err != nil {
			engineErr = fmt.Errorf("read embedded rule %s: %w", path, err)
			return
		}
		if err := e.Load(ctx, path, bytes.NewReader(data)); err != nil {
			engineErr = fmt.Errorf("load rule %s: %w", path, err)
			return
		}
	}

	engine = e
	runnerStatePool = sync.Pool{
		New: func() any {
			return ruleguard.NewRunnerState(engine)
		},
	}
}

func run(pass *analysis.Pass) (any, error) {
	engineOnce.Do(initEngine)
	if engineErr != nil {
		return nil, engineErr
	}
	if engine == nil {
		return nil, nil
	}

	ctx := &ruleguard.RunContext{
		Pkg:   pass.Pkg,
		Types: pass.TypesInfo,
		Sizes: pass.TypesSizes,
		Fset:  pass.Fset,
		Report: func(data *ruleguard.ReportData) {
			info := data.RuleInfo
			message := fmt.Sprintf("%s: %s (%s:%d)",
				info.Group.Name, data.Message,
				filepath.Base(info.Group.Filename), info.Line)

			diag := analysis.Diagnostic{
				Pos:     data.Node.Pos(),
				Message: message,
			}
			if data.Suggestion != nil {
				s := data.Suggestion
				diag.SuggestedFixes = []analysis.SuggestedFix{
					{
						Message: "suggested replacement",
						TextEdits: []analysis.TextEdit{
							{
								Pos:     s.From,
								End:     s.To,
								NewText: s.Replacement,
							},
						},
					},
				}
			}
			pass.Report(diag)
		},
	}

	state := runnerStatePool.Get().(*ruleguard.RunnerState)
	ctx.State = state
	defer runnerStatePool.Put(state)

	for _, f := range pass.Files {
		if err := engine.Run(ctx, f); err != nil {
			return nil, err
		}
	}

	return nil, nil
}
