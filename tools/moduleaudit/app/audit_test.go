// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"go/parser"
	"go/token"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

const (
	alphaConfig = `package alpha

type ModuleConfig struct{}
`
	alphaInit = `package alpha

import "github.com/dsx-ai-factory/remediation-orchestrator/modules"

func init() {
	modules.RegisterConstruct("alpha", func(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra) (modules.Module, error) {
		return nil, nil
	})
}
`
	alphaImport = "github.com/dsx-ai-factory/remediation-orchestrator/modules/alpha"
	listFile    = "modules/all/modules_generated.go"
	listImport  = "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
	testHeader  = "// SPDX-License-Identifier: Apache-2.0\n"
	testDoc     = "Package all links every module that registers itself."
)

// testTree is a tree at the workspace root, like the public binary's.
func testTree() Tree {
	return Tree{
		Root:         ".",
		ImportPrefix: "github.com/dsx-ai-factory/remediation-orchestrator",
		List:         listFile,
		Doc:          testDoc,
		Header:       testHeader,
		Regenerate:   "Run `bazel run //tools/moduleaudit`.",
	}
}

func fsOf(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for p, src := range files {
		fsys[p] = &fstest.MapFile{Data: []byte(src)}
	}
	return fsys
}

func audit(t *testing.T, tree Tree, files map[string]string) report {
	t.Helper()
	r, err := tree.audit(fsOf(files))
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	return r
}

// ruleFindings drops the finding for the generated list, which every
// in-memory tree lacks.
func ruleFindings(tree Tree, r report) []string {
	var out []string
	for _, f := range r.findings {
		if f.pos != tree.List {
			out = append(out, f.String())
		}
	}
	return out
}

func listFindings(tree Tree, r report) []string {
	var out []string
	for _, f := range r.findings {
		if f.pos == tree.List {
			out = append(out, f.String())
		}
	}
	return out
}

func requireOneFinding(t *testing.T, tree Tree, r report, substrs ...string) {
	t.Helper()
	findings := ruleFindings(tree, r)
	if len(findings) != 1 {
		t.Fatalf("expected one finding containing %q, got %d: %q", substrs, len(findings), findings)
	}
	for _, s := range substrs {
		if !strings.Contains(findings[0], s) {
			t.Fatalf("expected the finding to contain %q, got %q", s, findings[0])
		}
	}
}

func requireNoFindings(t *testing.T, tree Tree, r report) {
	t.Helper()
	if findings := ruleFindings(tree, r); len(findings) != 0 {
		t.Fatalf("expected no findings, got %q", findings)
	}
}

// A workspace without the modules directory is the wrong root, even when Root
// is the workspace root itself.
func TestMissingModulesDirectoryIsAnError(t *testing.T) {
	_, err := testTree().audit(fsOf(map[string]string{"cmd/tool/main.go": "package main\n"}))
	if !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "read modules (run from the workspace root or pass --root)") {
		t.Fatalf("audit error = %v, want a wrapped fs.ErrNotExist that says where to run from", err)
	}
}

// deniedFS fails to open the modules directory with a permission error.
type deniedFS struct{ files fstest.MapFS }

func (d deniedFS) Open(name string) (fs.File, error) {
	if name == "modules" {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrPermission}
	}
	return d.files.Open(name)
}

func TestUnreadableModulesDirectoryErrorHasNoHint(t *testing.T) {
	_, err := testTree().audit(deniedFS{fsOf(map[string]string{"modules/modules.go": "package modules\n"})})
	if !errors.Is(err, fs.ErrPermission) || strings.Contains(err.Error(), "run from the workspace root") {
		t.Fatalf("audit error = %v, want the permission error without the workspace root hint", err)
	}
}

func TestRegisteringModulePasses(t *testing.T) {
	r := audit(t, testTree(), map[string]string{
		"modules/alpha/config.go": alphaConfig,
		"modules/alpha/init.go":   alphaInit,
	})
	requireNoFindings(t, testTree(), r)
	if !slices.Equal(r.packages, []string{alphaImport}) {
		t.Fatalf("Packages = %q, want alpha", r.packages)
	}
}

func TestFindsRegistrationUnderAnyImportName(t *testing.T) {
	r := audit(t, testTree(), map[string]string{
		"modules/alpha/config.go": alphaConfig,
		"modules/alpha/init.go": `package alpha

import m "github.com/dsx-ai-factory/remediation-orchestrator/modules"

func init() {
	m.RegisterConstruct("alpha", func(cfg *ModuleConfig, l *m.Loader, infra m.Infra) (m.Module, error) { return nil, nil })
}
`,
	})
	requireNoFindings(t, testTree(), r)
	if len(r.packages) != 1 {
		t.Fatalf("Packages = %q, want alpha", r.packages)
	}
}

func TestFindsRegistrationWithTypeArguments(t *testing.T) {
	for name, call := range map[string]string{
		"one type argument":  `modules.RegisterConstruct[ModuleConfig]("alpha", construct)`,
		"two type arguments": `modules.RegisterConstruct[ModuleConfig, *ModuleConfig]("alpha", construct)`,
	} {
		t.Run(name, func(t *testing.T) {
			r := audit(t, testTree(), map[string]string{
				"modules/alpha/config.go": alphaConfig,
				"modules/alpha/init.go": `package alpha

import "github.com/dsx-ai-factory/remediation-orchestrator/modules"

func init() {
	` + call + `
}

func construct(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra) (modules.Module, error) { return nil, nil }
`,
			})
			requireNoFindings(t, testTree(), r)
			if len(r.packages) != 1 {
				t.Fatalf("Packages = %q, want alpha", r.packages)
			}
		})
	}
}

// A family's constructor takes its config first, then the table name, so the
// audit reads the config the way it does for RegisterConstruct. A constructor
// that takes the name first is one it cannot read.
func TestFindsRegistrationThroughRegisterFamily(t *testing.T) {
	for name, tc := range map[string]struct {
		decls   string
		finding string
	}{
		"function literal": {decls: `func init() {
	modules.RegisterFamily("alpha_", func(cfg *ModuleConfig, name string, l *modules.Loader, infra modules.Infra) (modules.Module, error) { return nil, nil })
}
`},
		"function declared in the package": {decls: `func init() {
	modules.RegisterFamily("alpha_", construct)
}

func construct(cfg *ModuleConfig, name string, l *modules.Loader, infra modules.Infra) (modules.Module, error) { return nil, nil }
`},
		"name before the config": {decls: `func init() {
	modules.RegisterFamily("alpha_", construct)
}

func construct(name string, cfg *ModuleConfig, l *modules.Loader, infra modules.Infra) (modules.Module, error) { return nil, nil }
`, finding: "cannot tell which ModuleConfig this registration builds."},
	} {
		t.Run(name, func(t *testing.T) {
			r := audit(t, testTree(), map[string]string{
				"modules/alpha/config.go": alphaConfig,
				"modules/alpha/init.go":   "package alpha\n\nimport \"github.com/dsx-ai-factory/remediation-orchestrator/modules\"\n\n" + tc.decls,
			})
			if tc.finding == "" {
				requireNoFindings(t, testTree(), r)
				if len(r.packages) != 1 {
					t.Fatalf("Packages = %q, want alpha", r.packages)
				}
				return
			}
			findings := ruleFindings(testTree(), r)
			if len(findings) != 2 || !slices.ContainsFunc(findings, func(f string) bool { return strings.Contains(f, tc.finding) }) {
				t.Fatalf("expected the unreadable registration and the unregistered module, got %q", findings)
			}
		})
	}
}

// Only the registration functions, called through the modules import, count.
func TestRegistrationNeedsARegistrationFunctionOfModules(t *testing.T) {
	t.Run("another modules function alongside", func(t *testing.T) {
		r := audit(t, testTree(), map[string]string{
			"modules/alpha/config.go": alphaConfig,
			"modules/alpha/init.go": `package alpha

import "github.com/dsx-ai-factory/remediation-orchestrator/modules"

func init() {
	modules.RegisterModuleDescriptor("alpha", modules.ModuleRegistration{})
	modules.RegisterConstruct("alpha", func(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra) (modules.Module, error) { return nil, nil })
}
`,
		})
		requireNoFindings(t, testTree(), r)
	})
	t.Run("RegisterConstruct of another package", func(t *testing.T) {
		r := audit(t, testTree(), map[string]string{
			"modules/alpha/config.go": alphaConfig,
			"modules/alpha/init.go": `package alpha

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/other"
)

func init() {
	other.RegisterConstruct("alpha", func(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra) (modules.Module, error) { return nil, nil })
}
`,
		})
		requireOneFinding(t, testTree(), r, "modules/alpha: declares ModuleConfig but nothing registers it")
	})
}

// A wiring package that builds another package's ModuleConfig credits that
// package, and the wiring package is what the list links.
func TestRegistrationCountsForTheConfigTypesPackage(t *testing.T) {
	r := audit(t, testTree(), map[string]string{
		"modules/secret/beta/config.go": "package beta\n\ntype ModuleConfig struct{}\n",
		"modules/secret/wiring/init.go": `package wiring

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/secret/beta"
)

func init() {
	modules.RegisterConstruct("beta", func(cfg *beta.ModuleConfig, l *modules.Loader, infra modules.Infra) (modules.Module, error) { return nil, nil })
}
`,
	})
	requireNoFindings(t, testTree(), r)
	if !slices.Equal(r.packages, []string{"github.com/dsx-ai-factory/remediation-orchestrator/modules/secret/wiring"}) {
		t.Fatalf("Packages = %q, want the wiring package", r.packages)
	}
}

func TestIgnoresTestFiles(t *testing.T) {
	r := audit(t, testTree(), map[string]string{
		"modules/alpha/config.go":    alphaConfig,
		"modules/alpha/init_test.go": alphaInit,
	})
	requireOneFinding(t, testTree(), r, "modules/alpha: declares ModuleConfig but nothing registers it")
}

func TestRootModulesPackageIsNotAModule(t *testing.T) {
	r := audit(t, testTree(), map[string]string{
		"modules/modules.go": "package modules\n\ntype ModuleConfig interface{ Validate() error }\n",
	})
	requireNoFindings(t, testTree(), r)
}

func TestUnregisteredModuleOffTheListsFails(t *testing.T) {
	r := audit(t, testTree(), map[string]string{"modules/alpha/config.go": alphaConfig})
	requireOneFinding(t, testTree(), r, "modules/alpha: declares ModuleConfig but nothing registers it", "notModules")
}

// The audit finds modules by their ModuleConfig, so a listed package without
// one could leave its list unnoticed.
func TestListedPackageWithoutModuleConfigFails(t *testing.T) {
	tree := testTree()
	tree.NotModules = map[string]string{"alpha": "a library"}
	t.Run("on notModules", func(t *testing.T) {
		r := audit(t, tree, map[string]string{"modules/alpha/module.go": "package alpha\n"})
		requireOneFinding(t, tree, r, "notModules lists alpha, which declares no ModuleConfig", "Delete the entry")
	})
	// A module that registers through a config type with another name gets
	// only the registered-entry finding.
	t.Run("on notModules and registering", func(t *testing.T) {
		r := audit(t, tree, map[string]string{
			"modules/alpha/config.go": "package alpha\n\ntype Config struct{}\n\nfunc (Config) Validate() error { return nil }\n",
			"modules/alpha/init.go":   strings.ReplaceAll(alphaInit, "*ModuleConfig", "*Config"),
		})
		requireOneFinding(t, tree, r, "notModules lists alpha, which registers at")
	})
}

func TestNotModuleThatRegistersFails(t *testing.T) {
	tree := testTree()
	tree.NotModules = map[string]string{"alpha": "a library"}
	r := audit(t, tree, map[string]string{
		"modules/alpha/config.go": alphaConfig,
		"modules/alpha/init.go":   alphaInit,
	})
	requireOneFinding(t, tree, r, "notModules lists alpha, which registers at", "delete the entry")
}

func TestListEntryWithoutPackageFails(t *testing.T) {
	tree := testTree()
	tree.NotModules = map[string]string{"gone": "a library"}
	r := audit(t, tree, map[string]string{"modules/modules.go": "package modules\n"})
	requireOneFinding(t, tree, r, "notModules names gone, but the modules directory holds no Go package there")
}

func TestNotModuleWithoutReasonFails(t *testing.T) {
	tree := testTree()
	tree.NotModules = map[string]string{"alpha": " "}
	r := audit(t, tree, map[string]string{"modules/alpha/config.go": alphaConfig})
	requireOneFinding(t, tree, r, "notModules entry alpha has no reason")
}

func TestRegistrationOutsideInitFails(t *testing.T) {
	for name, tc := range map[string]struct {
		decl  string
		where string
	}{
		"a plain function": {decl: "func register() {\n\tmodules.RegisterConstruct(\"alpha\", construct)\n}\n", where: "runs from register"},
		"a package var":    {decl: "var _ = func() bool {\n\tmodules.RegisterConstruct(\"alpha\", construct)\n\treturn true\n}()\n", where: "runs from a package-level declaration"},
		"a method init":    {decl: "type registrar struct{}\n\nfunc (registrar) init() {\n\tmodules.RegisterConstruct(\"alpha\", construct)\n}\n", where: "runs from method init"},
	} {
		t.Run(name, func(t *testing.T) {
			r := audit(t, testTree(), map[string]string{
				"modules/alpha/config.go": alphaConfig,
				"modules/alpha/init.go": "package alpha\n\nimport \"github.com/dsx-ai-factory/remediation-orchestrator/modules\"\n\n" + tc.decl +
					"\nfunc construct(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra) (modules.Module, error) { return nil, nil }\n",
			})
			requireOneFinding(t, testTree(), r, tc.where, "Call it from func init")
		})
	}
}

func TestRegistrationOutsideModulesTreeFails(t *testing.T) {
	r := audit(t, testTree(), map[string]string{
		"modules/alpha/config.go": alphaConfig,
		"elsewhere/init.go": `package elsewhere

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/alpha"
)

func init() {
	modules.RegisterConstruct("alpha", func(cfg *alpha.ModuleConfig, l *modules.Loader, infra modules.Infra) (modules.Module, error) { return nil, nil })
}
`,
	})
	requireOneFinding(t, testTree(), r, "elsewhere/init.go:9", "is called outside the modules directory")
	if len(r.packages) != 0 {
		t.Fatalf("a package outside the modules tree must not join the list, got %q", r.packages)
	}
}

func TestDotImportOfModulesFails(t *testing.T) {
	for name, imports := range map[string]string{
		"the only import": `. "github.com/dsx-ai-factory/remediation-orchestrator/modules"`,
		// A second dot import sorts after the modules one, so a map keyed by the
		// local name would keep only the second.
		"before another dot import": `. "github.com/dsx-ai-factory/remediation-orchestrator/modules"
	. "github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"`,
	} {
		t.Run(name, func(t *testing.T) {
			r := audit(t, testTree(), map[string]string{
				"modules/alpha/config.go": alphaConfig,
				"modules/alpha/init.go":   "package alpha\n\nimport (\n\t" + imports + "\n)\n\nvar _ Loader\n",
			})
			findings := ruleFindings(testTree(), r)
			if len(findings) != 2 || !slices.ContainsFunc(findings, func(f string) bool { return strings.Contains(f, "dot import of") }) {
				t.Fatalf("expected the dot import and the unregistered module, got %q", findings)
			}
		})
	}
}

// Another package's function is the shape constructorcheck rejects, so the
// audit does not read the config from type arguments either.
func TestUnresolvableConfigTypeFails(t *testing.T) {
	for name, call := range map[string]string{
		"another package's function":           `modules.RegisterConstruct("alpha", other.New)`,
		"with explicit type arguments as well": `modules.RegisterConstruct[ModuleConfig]("alpha", other.New)`,
	} {
		t.Run(name, func(t *testing.T) {
			r := audit(t, testTree(), map[string]string{
				"modules/alpha/config.go": alphaConfig,
				"modules/alpha/init.go": `package alpha

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/other"
)

func init() {
	` + call + `
}
`,
			})
			findings := ruleFindings(testTree(), r)
			const want = "cannot tell which ModuleConfig this registration builds. Pass a function literal or a function declared in this package."
			if len(findings) != 2 || !slices.ContainsFunc(findings, func(f string) bool { return strings.HasSuffix(f, want) }) {
				t.Fatalf("expected the unresolvable registration and the unregistered module, got %q", findings)
			}
		})
	}
}

// A tree below the workspace root resolves its modules directory and import
// paths from Root, ignores files outside Root, and links its LeadingImports.
func TestTreeBelowTheWorkspaceRoot(t *testing.T) {
	tree := Tree{
		Root:           "sub",
		ImportPrefix:   "example.com/sub",
		List:           "sub/lists/modules_generated.go",
		Doc:            testDoc,
		Header:         testHeader,
		LeadingImports: []string{"example.com/base/all"},
	}
	r := audit(t, tree, map[string]string{
		"sub/modules/beta/config.go": "package beta\n\ntype ModuleConfig struct{}\n",
		"sub/modules/wiring/init.go": `package wiring

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"example.com/sub/modules/beta"
)

func init() {
	modules.RegisterConstruct("beta", func(cfg *beta.ModuleConfig, l *modules.Loader, infra modules.Infra) (modules.Module, error) { return nil, nil })
}
`,
		"other/modules/alpha/config.go": alphaConfig,
	})
	requireNoFindings(t, tree, r)
	if !slices.Equal(r.packages, []string{"example.com/sub/modules/wiring"}) {
		t.Fatalf("Packages = %q, want the wiring package", r.packages)
	}
	file, err := parser.ParseFile(token.NewFileSet(), "", r.list, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	var imports []string
	for _, imp := range file.Imports {
		imports = append(imports, importPathOf(imp))
	}
	if file.Name.Name != "lists" || !slices.Equal(imports, []string{"example.com/base/all", "example.com/sub/modules/wiring"}) {
		t.Fatalf("package %s imports %q, want package lists with the leading list and wiring", file.Name.Name, imports)
	}
}

func TestStaleListFails(t *testing.T) {
	tree := testTree()
	files := map[string]string{
		"modules/alpha/config.go": alphaConfig,
		"modules/alpha/init.go":   alphaInit,
	}
	missing := audit(t, tree, files)
	if !slices.Equal(listFindings(tree, missing), []string{listFile + ": the generated list is missing. Run `bazel run //tools/moduleaudit`."}) || !missing.stale {
		t.Fatalf("expected the missing list, got %q", missing.findings)
	}

	stale, err := renderList("all", testDoc, testHeader, []string{"github.com/dsx-ai-factory/remediation-orchestrator/modules/gone"})
	if err != nil {
		t.Fatal(err)
	}
	files[listFile] = string(stale)
	r := audit(t, tree, files)
	if !slices.ContainsFunc(listFindings(tree, r), func(f string) bool {
		return strings.Contains(f, "is stale (add: "+alphaImport+"; drop: github.com/dsx-ai-factory/remediation-orchestrator/modules/gone)")
	}) {
		t.Fatalf("expected the stale list, got %q", r.findings)
	}

	files[listFile] = string(r.list)
	current := audit(t, tree, files)
	if len(current.findings) != 0 || current.stale {
		t.Fatalf("expected the current list to pass, got %q", current.findings)
	}
}

// A hand edit that keeps the imports still makes the list stale, and the
// message has no imports to name.
func TestEditedListWithTheRightImportsIsStale(t *testing.T) {
	tree := testTree()
	files := map[string]string{
		"modules/alpha/config.go": alphaConfig,
		"modules/alpha/init.go":   alphaInit,
	}
	files[listFile] = string(audit(t, tree, files).list) + "\n// edited by hand\n"
	want := listFile + ": the generated list is stale. " + tree.Regenerate
	if got := listFindings(tree, audit(t, tree, files)); !slices.Equal(got, []string{want}) {
		t.Fatalf("list findings = %q, want %q", got, want)
	}
}

func TestUnreadableListIsReported(t *testing.T) {
	r := audit(t, testTree(), map[string]string{
		"modules/alpha/config.go": alphaConfig,
		"modules/alpha/init.go":   alphaInit,
		// A directory where the list belongs.
		listFile + "/keep": "",
	})
	if !slices.ContainsFunc(listFindings(testTree(), r), func(f string) bool {
		return strings.HasPrefix(f, listFile+": cannot read the generated list: ")
	}) {
		t.Fatalf("expected the unreadable list, got %q", r.findings)
	}
}

// The walk skips the directories the Go build ignores, so a file there that
// does not parse is not the audit's to report.
func TestLoadSkipsDirectoriesTheBuildIgnores(t *testing.T) {
	for _, dir := range []string{"testdata", "third_party", "node_modules", ".hidden", "_ignored"} {
		t.Run(dir, func(t *testing.T) {
			requireNoFindings(t, testTree(), audit(t, testTree(), map[string]string{
				"modules/alpha/config.go":             alphaConfig,
				"modules/alpha/init.go":               alphaInit,
				"modules/alpha/" + dir + "/broken.go": "package broken\n\nimport (\n",
			}))
		})
	}
}

func TestLinkPointWithoutListFails(t *testing.T) {
	tree := testTree()
	tree.LinkPoints = []string{"cmd/tool/main.go"}
	r := audit(t, tree, map[string]string{"modules/modules.go": "package modules\n", "cmd/tool/main.go": "package main\n\nfunc main() {}\n"})
	requireOneFinding(t, tree, r, "cmd/tool/main.go: does not import "+listImport+". What this file builds through the loader would miss every module that registers itself. Add `_ \""+listImport+"\"`.")
}

func TestLinkPointImportingListPasses(t *testing.T) {
	tree := testTree()
	tree.LinkPoints = []string{"cmd/tool/main.go"}
	r := audit(t, tree, map[string]string{"modules/modules.go": "package modules\n", "cmd/tool/main.go": "package main\n\nimport _ \"" + listImport + "\"\n\nfunc main() {}\n"})
	requireNoFindings(t, tree, r)
}

// A renamed or deleted link point is a stale entry. Asking the file to import
// the list would name the wrong fix.
func TestLinkPointThatDoesNotExistFails(t *testing.T) {
	tree := testTree()
	tree.LinkPoints = []string{"cmd/absent/main.go"}
	r := audit(t, tree, map[string]string{"modules/modules.go": "package modules\n", "cmd/tool/main.go": "package main\n\nfunc main() {}\n"})
	requireOneFinding(t, tree, r, "tools/moduleaudit/lists.go: linkPoints names cmd/absent/main.go, which does not exist. Fix the path or delete the entry.")
}

func TestUnreadableLinkPointIsAnError(t *testing.T) {
	for name, tc := range map[string]struct {
		point string
		want  string
	}{
		// load skips tests, so the link point is the only place a test file's
		// syntax error can surface.
		"a test file that does not parse": {point: "cmd/tool/link_test.go", want: "parse link point cmd/tool/link_test.go"},
		"a directory":                     {point: "cmd/tool", want: "read link point cmd/tool"},
	} {
		t.Run(name, func(t *testing.T) {
			tree := testTree()
			tree.LinkPoints = []string{tc.point}
			_, err := tree.audit(fsOf(map[string]string{
				"modules/modules.go":    "package modules\n",
				"cmd/tool/main.go":      "package main\n\nfunc main() {}\n",
				"cmd/tool/link_test.go": "package main\n\nimport (\n",
			}))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("audit error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestLibraryImportingListFails(t *testing.T) {
	tree := testTree()
	r := audit(t, tree, map[string]string{
		"sdk/lib/lib.go": "package lib\n\nimport _ \"" + listImport + "\"\n",
		// A second blank import sorts after the list, so a map keyed by the
		// local name would keep only the second.
		"sdk/linker/linker.go": "package linker\n\nimport (\n\t_ \"" + listImport + "\"\n\t_ \"github.com/dsx-ai-factory/remediation-orchestrator/modules/command\"\n)\n",
		"modules/all/doc.go":   "package all\n\nimport _ \"" + listImport + "\"\n",
		"sdk/lib/lib_test.go":  "package lib\n\nimport _ \"" + listImport + "\"\n",
		"cmd/tool/main.go":     "package main\n\nimport _ \"" + listImport + "\"\n\nfunc main() {}\n",
	})
	want := []string{
		"sdk/lib/lib.go: package lib imports " + listImport,
		"sdk/linker/linker.go: package linker imports " + listImport,
	}
	findings := ruleFindings(tree, r)
	if len(findings) != len(want) {
		t.Fatalf("expected %d findings, got %q", len(want), findings)
	}
	for i, prefix := range want {
		if !strings.HasPrefix(findings[i], prefix) {
			t.Fatalf("finding %d = %q, want prefix %q", i, findings[i], prefix)
		}
	}
}

// A library may not link one of the LeadingImports either, except the list
// itself and a library on LinkLibraries.
func TestLibraryImportingALeadingListFails(t *testing.T) {
	tree := Tree{
		Root:           "sub",
		ImportPrefix:   "example.com/sub",
		List:           "sub/lists/modules_generated.go",
		Doc:            testDoc,
		Header:         testHeader,
		LeadingImports: []string{"example.com/base/all"},
		LinkLibraries:  []string{"sub/integration"},
	}
	r := audit(t, tree, map[string]string{
		"sub/modules/modules.go":          "package modules\n",
		"sub/lib/lib.go":                  "package lib\n\nimport _ \"example.com/base/all\"\n",
		"sub/lists/handwritten.go":        "package lists\n\nimport _ \"example.com/base/all\"\n",
		"sub/integration/modules_link.go": "package integration\n\nimport _ \"example.com/sub/lists\"\n",
		// Only the library itself is exempt, not the packages below it.
		"sub/integration/sim/sim.go": "package sim\n\nimport _ \"example.com/sub/lists\"\n",
	})
	want := []string{
		"sub/integration/sim/sim.go: package sim imports example.com/sub/lists",
		"sub/lib/lib.go: package lib imports example.com/base/all",
	}
	findings := ruleFindings(tree, r)
	if len(findings) != len(want) {
		t.Fatalf("expected %d findings, got %q", len(want), findings)
	}
	for i, prefix := range want {
		if !strings.HasPrefix(findings[i], prefix) {
			t.Fatalf("finding %d = %q, want prefix %q", i, findings[i], prefix)
		}
	}
}

const testLinkImport = "github.com/dsx-ai-factory/remediation-orchestrator/modules/testlink"

// testLinkTree is a tree whose tests import a library in place of the list,
// like the public binary's.
func testLinkTree() Tree {
	tree := testTree()
	tree.TestLink = "modules/testlink"
	return tree
}

func TestTestLinkLibraryImportingListPasses(t *testing.T) {
	tree := testLinkTree()
	r := audit(t, tree, map[string]string{
		"modules/modules.go":       "package modules\n",
		"modules/testlink/link.go": "package testlink\n\nimport _ \"" + listImport + "\"\n",
	})
	requireNoFindings(t, tree, r)
}

// A test link point imports the TestLink library, so a build can point that
// library at another list. Any other link point imports the list.
func TestLinkPointsOfATestLinkTree(t *testing.T) {
	for name, tc := range map[string]struct {
		point, imports, want string
	}{
		"a test that imports the TestLink library": {point: "sdk/lib/modules_link_test.go", imports: testLinkImport},
		"a test that imports neither":              {point: "sdk/lib/modules_link_test.go", want: "sdk/lib/modules_link_test.go: does not import " + testLinkImport + "."},
		"a main package that imports the list":     {point: "cmd/tool/main.go", imports: listImport},
		"a main package that imports the library":  {point: "cmd/tool/main.go", imports: testLinkImport, want: "cmd/tool/main.go: does not import " + listImport + "."},
	} {
		t.Run(name, func(t *testing.T) {
			tree := testLinkTree()
			tree.LinkPoints = []string{tc.point}
			src := "package main\n"
			if tc.imports != "" {
				src += "\nimport _ \"" + tc.imports + "\"\n"
			}
			r := audit(t, tree, map[string]string{"modules/modules.go": "package modules\n", tc.point: src})
			if tc.want == "" {
				requireNoFindings(t, tree, r)
				return
			}
			requireOneFinding(t, tree, r, tc.want)
		})
	}
}

func TestTestImportingListOfATestLinkTreeFails(t *testing.T) {
	tree := testLinkTree()
	r := audit(t, tree, map[string]string{
		"modules/modules.go": "package modules\n",
		// A test of the list itself links the list.
		"modules/all/registration_test.go": "package all_test\n\nimport _ \"" + listImport + "\"\n",
		"sdk/lib/lib_test.go":              "package lib\n\nimport _ \"" + listImport + "\"\n",
		"sdk/lib/testdata/fixture_test.go": "package fixture\n\nimport _ \"" + listImport + "\"\n",
	})
	requireOneFinding(t, tree, r, "sdk/lib/lib_test.go: imports "+listImport+". A test imports "+testLinkImport+", so a build can point it at a list that links more modules.")
}

// A tree without a TestLink has no library for its tests to import, so they
// import the list.
func TestTestLinkPointWithoutATestLinkImportsList(t *testing.T) {
	tree := testTree()
	tree.LinkPoints = []string{"sdk/lib/modules_link_test.go"}
	r := audit(t, tree, map[string]string{
		"modules/modules.go":           "package modules\n",
		"sdk/lib/modules_link_test.go": "package lib\n\nimport _ \"" + listImport + "\"\n",
	})
	requireNoFindings(t, tree, r)
}

var generatedMarker = regexp.MustCompile(`(?m)^// Code generated .* DO NOT EDIT\.$`)

func TestRenderedListIsMarkedGeneratedAndStable(t *testing.T) {
	imports := []string{alphaImport, "github.com/dsx-ai-factory/remediation-orchestrator/modules/beta"}
	out, err := renderList("all", testDoc, testHeader, imports)
	if err != nil {
		t.Fatal(err)
	}
	src := string(out)
	if !strings.HasPrefix(src, testHeader) {
		t.Fatalf("the list must start with the tree's license header:\n%s", src)
	}
	if !generatedMarker.MatchString(src) {
		t.Fatalf("the list must carry Go's generated-file marker:\n%s", src)
	}
	again, err := renderList("all", testDoc, testHeader, imports)
	if err != nil || string(again) != src {
		t.Fatalf("rendering must be stable, got %v", err)
	}
	file, err := parser.ParseFile(token.NewFileSet(), "", out, parser.ParseComments)
	if err != nil {
		t.Fatalf("the list must parse: %v", err)
	}
	if file.Name.Name != "all" || len(file.Imports) != 2 {
		t.Fatalf("package %s with %d imports", file.Name.Name, len(file.Imports))
	}
}
