// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package app finds every module package in one source tree that registers
// itself, writes the list that links them into a binary, and fails on a module
// package that does not register.
package app

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/analysis/passes/constructorcheck"
)

const (
	modulesImport = "github.com/dsx-ai-factory/remediation-orchestrator/modules"
	listsFile     = "tools/moduleaudit/lists.go"
)

// Tree is the source tree one binary audits. The public binary audits the
// public modules and a private wrapper audits the private ones, so no list has
// two writers. Paths are relative to the workspace root.
type Tree struct {
	Root           string            // the directory the audit walks, which holds the modules directory
	ImportPrefix   string            // the import path of Root
	List           string            // the generated list, a file under Root
	Doc            string            // the list's package doc
	Header         string            // the list's license header
	Regenerate     string            // the commands that bring the list up to date
	LeadingImports []string          // the lists this tree's list also links
	LinkLibraries  []string          // the library directories that may link the list
	TestLink       string            // the directory of the library that tests import in place of the list, or empty when they import the list
	NotModules     map[string]string // relative to the modules directory, with the reason
	LinkPoints     []string          // the files that build modules through the loader, each of which must import the list, or the TestLink library for a test
}

// finding is one audit failure, printed as "pos: message".
type finding struct {
	pos     string
	message string
}

// String has a value receiver because Run prints finding values.
func (f finding) String() string { return f.pos + ": " + f.message }

// report is the result of one audit.
type report struct {
	packages []string  // registering packages, as import paths
	list     []byte    // the rendered list
	stale    bool      // the list file differs from list
	findings []finding // sorted, and including one for a stale list
}

type sourceFile struct {
	path string
	dir  string
	fset *token.FileSet
	file *ast.File // the full parse when needed, otherwise imports only
	full bool
	// imports maps each import's local name to its path, for resolving a
	// pkg.ModuleConfig qualifier. Every blank import shares "_" and every dot
	// import shares ".", so rules that need every import read file.Imports.
	imports map[string]string
}

type registration struct {
	site      string // path:line
	dir       string // the registering package
	configDir string // the package of the ModuleConfig it builds
}

// audit walks the tree in fsys, which is rooted at the workspace root, and
// applies every rule.
func (t Tree) audit(fsys fs.FS) (report, error) {
	files, tests, packages, err := t.load(fsys)
	if err != nil {
		return report{}, err
	}
	var findings []finding
	add := func(pos, format string, args ...any) {
		findings = append(findings, finding{pos: pos, message: fmt.Sprintf(format, args...)})
	}

	funcs := map[string]map[string]funcDecl{} // dir to package-level function by name
	for _, f := range files {
		if !f.full {
			continue
		}
		for _, decl := range f.file.Decls {
			if fd, ok := decl.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Body != nil {
				if funcs[f.dir] == nil {
					funcs[f.dir] = map[string]funcDecl{}
				}
				funcs[f.dir][fd.Name.Name] = funcDecl{decl: fd, file: f}
			}
		}
	}

	var regs []registration
	moduleDirs := map[string]string{} // module dir relative to its modules directory, to its path
	for _, f := range files {
		if f.full && t.underModules(f.dir) && declaresModuleConfig(f.file) {
			moduleDirs[t.relModules(f.dir)] = f.dir
		}
		if f.full {
			regs = append(regs, t.registrations(f, funcs, add)...)
		}
		t.checkListImport(f, add)
	}
	for _, f := range tests {
		t.checkTestImport(f, add)
	}

	registered := map[string]string{} // module dir relative to its modules directory, to its first site
	registering := map[string]bool{}  // registering package dirs
	for _, r := range regs {
		if t.underModules(r.configDir) {
			if _, seen := registered[t.relModules(r.configDir)]; !seen {
				registered[t.relModules(r.configDir)] = r.site
			}
		}
		if t.underModules(r.dir) {
			registering[r.dir] = true
		}
	}

	t.checkLists(packages, registered, moduleDirs, add)
	if err = t.checkLinkPoints(fsys, add); err != nil {
		return report{}, err
	}

	var out report
	for dir := range registering {
		out.packages = append(out.packages, t.importPath(dir))
	}
	sort.Strings(out.packages)

	out.list, err = renderList(path.Base(path.Dir(t.List)), t.Doc, t.Header, append(slices.Clone(t.LeadingImports), out.packages...))
	if err != nil {
		return report{}, err
	}
	if msg := drift(fsys, t.List, out.list); msg != "" {
		out.stale = true
		add(t.List, "%s %s", msg, t.Regenerate)
	}

	sort.Slice(findings, func(i, j int) bool { return findings[i].String() < findings[j].String() })
	out.findings = findings
	return out, nil
}

// load parses every Go file under Root that the audit can need, and returns
// the directories under the modules directory that hold a Go package. It
// returns the test files apart, and only for a tree with a TestLink, since no
// other rule reads a test.
func (t Tree) load(fsys fs.FS) ([]*sourceFile, []*sourceFile, map[string]bool, error) {
	modules := path.Join(t.Root, "modules")
	_, err := fs.Stat(fsys, modules)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil, fmt.Errorf("read %s (run from the workspace root or pass --root): %w", modules, err)
	}
	if err != nil {
		return nil, nil, nil, err
	}
	var files, tests []*sourceFile
	packages := map[string]bool{}
	err = fs.WalkDir(fsys, t.Root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if p != t.Root && (name == "testdata" || name == "third_party" || name == "node_modules" ||
				strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")) {
				return fs.SkipDir
			}
			return nil
		}
		test := strings.HasSuffix(name, "_test.go")
		if !strings.HasSuffix(name, ".go") || test && t.TestLink == "" {
			return nil
		}
		src, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		f, err := t.parseFile(p, src)
		if err != nil {
			return err
		}
		if test {
			tests = append(tests, f)
			return nil
		}
		if t.underModules(f.dir) {
			packages[t.relModules(f.dir)] = true
		}
		files = append(files, f)
		return nil
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return files, tests, packages, nil
}

func (t Tree) parseFile(p string, src []byte) (*sourceFile, error) {
	f := &sourceFile{path: p, dir: path.Dir(p), fset: token.NewFileSet(), imports: map[string]string{}}
	file, err := parser.ParseFile(f.fset, p, src, parser.ImportsOnly|parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", p, err)
	}
	needsBody := t.underModules(f.dir) && bytes.Contains(src, []byte("ModuleConfig"))
	for _, imp := range file.Imports {
		importPath := importPathOf(imp)
		if importPath == modulesImport {
			needsBody = true
		}
		name := path.Base(importPath)
		if imp.Name != nil {
			name = imp.Name.Name
		}
		f.imports[name] = importPath
	}
	if needsBody {
		file, err = parser.ParseFile(f.fset, p, src, parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", p, err)
		}
		f.full = true
	}
	f.file = file
	return f, nil
}

type funcDecl struct {
	decl *ast.FuncDecl
	file *sourceFile
}

// registrations returns the registration calls in f. It reports a call outside
// func init or outside the modules directory, a dot import of the modules
// package, and a constructor whose ModuleConfig cannot be read from syntax.
func (t Tree) registrations(f *sourceFile, funcs map[string]map[string]funcDecl, add func(string, string, ...any)) []registration {
	local := ""
	for _, imp := range f.file.Imports {
		if importPathOf(imp) != modulesImport {
			continue
		}
		switch {
		case imp.Name == nil:
			local = path.Base(modulesImport)
		case imp.Name.Name == ".":
			add(f.path, "dot import of %s. Import it by name, since the audit finds registrations through that name.", modulesImport)
		case imp.Name.Name != "_":
			local = imp.Name.Name
		}
	}
	if local == "" {
		return nil
	}
	var regs []registration
	for _, decl := range f.file.Decls {
		where := ""
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv != nil {
				where = "method " + d.Name.Name
			} else if d.Name.Name != "init" {
				where = d.Name.Name
			}
		case *ast.GenDecl:
			where = "a package-level declaration"
		}
		ast.Inspect(decl, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			fn, ok := registrationCall(call, local)
			if !ok {
				return true
			}
			site := fmt.Sprintf("%s:%d", f.path, f.fset.Position(call.Pos()).Line)
			if where != "" {
				add(site, "modules.%s runs from %s. Call it from func init, so the constructor exists as soon as the package is linked.", fn, where)
			}
			if !t.underModules(f.dir) {
				add(site, "modules.%s is called outside the modules directory. Register a module from its own package. A test adds a module with moduleloader.WithAdditionalModuleSpec.", fn)
			}
			configDir, ok := t.configPackage(f, call, funcs)
			if !ok {
				add(site, "cannot tell which ModuleConfig this registration builds. Pass a function literal or a function declared in this package.")
				return true
			}
			regs = append(regs, registration{site: site, dir: f.dir, configDir: configDir})
			return true
		})
	}
	return regs
}

// registrationCall reports whether call is a registration function called
// through local, with or without explicit type arguments, and returns the
// function's name.
func registrationCall(call *ast.CallExpr, local string) (string, bool) {
	fun := ast.Unparen(call.Fun)
	switch x := fun.(type) {
	case *ast.IndexExpr:
		fun = ast.Unparen(x.X)
	case *ast.IndexListExpr:
		fun = ast.Unparen(x.X)
	}
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok || id.Name != local || !constructorcheck.IsRegistrationFunc(sel.Sel.Name) {
		return "", false
	}
	return sel.Sel.Name, true
}

// configPackage returns the directory of the package that declares the
// ModuleConfig a registration builds, read from the pointer type of the
// constructor's first parameter. constructorcheck accepts only a function
// literal or a function declared in the registering package, and both carry
// that parameter in syntax.
func (t Tree) configPackage(f *sourceFile, call *ast.CallExpr, funcs map[string]map[string]funcDecl) (string, bool) {
	if len(call.Args) < 2 {
		return "", false
	}
	switch c := ast.Unparen(call.Args[1]).(type) {
	case *ast.FuncLit:
		return t.firstParamDir(f, c.Type)
	case *ast.Ident:
		if fd, ok := funcs[f.dir][c.Name]; ok {
			return t.firstParamDir(fd.file, fd.decl.Type)
		}
	}
	return "", false
}

func (t Tree) firstParamDir(f *sourceFile, ft *ast.FuncType) (string, bool) {
	if ft.Params == nil || len(ft.Params.List) == 0 {
		return "", false
	}
	star, ok := ft.Params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return "", false
	}
	return t.typeDir(f, star.X)
}

// typeDir returns the directory of the package that declares the named type
// T or pkg.T, as seen from f.
func (t Tree) typeDir(f *sourceFile, expr ast.Expr) (string, bool) {
	switch e := ast.Unparen(expr).(type) {
	case *ast.StarExpr:
		return t.typeDir(f, e.X)
	case *ast.Ident:
		return f.dir, true
	case *ast.SelectorExpr:
		pkg, ok := e.X.(*ast.Ident)
		if !ok {
			return "", false
		}
		importPath, ok := f.imports[pkg.Name]
		if !ok {
			return "", false
		}
		return t.dirOf(importPath)
	}
	return "", false
}

func declaresModuleConfig(file *ast.File) bool {
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			if ts, ok := spec.(*ast.TypeSpec); ok && ts.Name.Name == "ModuleConfig" {
				return true
			}
		}
	}
	return false
}

// checkLists applies the notModules rules and reports every module package
// that does not register.
func (t Tree) checkLists(packages map[string]bool, registered map[string]string, moduleDirs map[string]string, add func(string, string, ...any)) {
	for p, reason := range t.NotModules {
		if strings.TrimSpace(reason) == "" {
			add(listsFile, "notModules entry %s has no reason. Say why it declares ModuleConfig without being a module.", p)
		}
		if !packages[p] {
			add(listsFile, "notModules names %s, but the modules directory holds no Go package there. Fix the path or delete the entry.", p)
		}
		// The audit finds a module by its ModuleConfig, so an entry for a
		// package without one would never be noticed as stale.
		_, registers := registered[p]
		_, isModule := moduleDirs[p]
		if !registers && !isModule && packages[p] {
			add(listsFile, "notModules lists %s, which declares no ModuleConfig, so the entry no longer applies. Delete the entry.", p)
		}
		if site, ok := registered[p]; ok {
			add(listsFile, "notModules lists %s, which registers at %s. A package that registers is a module, so delete the entry.", p, site)
		}
	}
	for p, dir := range moduleDirs {
		if _, ok := registered[p]; ok {
			continue
		}
		if _, listed := t.NotModules[p]; listed {
			continue
		}
		add(dir, "declares ModuleConfig but nothing registers it. Call modules.RegisterConstruct from func init in this package, then run `bazel run //tools/moduleaudit`. If it is not a module, add it to notModules in tools/moduleaudit/lists.go with the reason.")
	}
}

// checkListImport reports a library that links this tree's list or one of its
// LeadingImports. Only a main package, a test, the TestLink library, or a
// library on LinkLibraries chooses which modules a binary builds. The list
// itself links its LeadingImports.
func (t Tree) checkListImport(f *sourceFile, add func(string, string, ...any)) {
	if f.file.Name.Name == "main" || f.dir == path.Dir(t.List) || f.dir == t.TestLink || slices.Contains(t.LinkLibraries, f.dir) {
		return
	}
	for _, imp := range f.file.Imports {
		if importPath := importPathOf(imp); importPath == t.listImport() || slices.Contains(t.LeadingImports, importPath) {
			add(f.path, "package %s imports %s. Only a main package, a test, or a library on LinkLibraries links a module list, so each binary chooses which modules it builds.", f.file.Name.Name, importPath)
		}
	}
}

// checkTestImport reports a test of a tree with a TestLink that imports the
// list. A test imports the TestLink library, so a build can point every test
// at another list. A test of the list itself links the list.
func (t Tree) checkTestImport(f *sourceFile, add func(string, string, ...any)) {
	if f.dir == path.Dir(t.List) {
		return
	}
	for _, imp := range f.file.Imports {
		if importPathOf(imp) == t.listImport() {
			add(f.path, "imports %s. A test imports %s, so a build can point it at a list that links more modules.", t.listImport(), t.importPath(t.TestLink))
		}
	}
}

// checkLinkPoints reports a file that builds modules without importing the
// list, and an entry that names no file. A test of a tree with a TestLink
// imports that library in place of the list. A link point it cannot read or
// parse is an error, since the audit cannot check it.
func (t Tree) checkLinkPoints(fsys fs.FS, add func(string, string, ...any)) error {
	for _, p := range t.LinkPoints {
		list := t.listImport()
		if t.TestLink != "" && strings.HasSuffix(p, "_test.go") {
			list = t.importPath(t.TestLink)
		}
		src, err := fs.ReadFile(fsys, p)
		if errors.Is(err, fs.ErrNotExist) {
			add(listsFile, "linkPoints names %s, which does not exist. Fix the path or delete the entry.", p)
			continue
		}
		if err != nil {
			return fmt.Errorf("read link point %s: %w", p, err)
		}
		file, err := parser.ParseFile(token.NewFileSet(), p, src, parser.ImportsOnly)
		if err != nil {
			return fmt.Errorf("parse link point %s: %w", p, err)
		}
		imports := map[string]bool{}
		for _, imp := range file.Imports {
			imports[importPathOf(imp)] = true
		}
		if !imports[list] {
			add(p, "does not import %s. What this file builds through the loader would miss every module that registers itself. Add `_ %q`.", list, list)
		}
	}
	return nil
}

// drift compares a list file with its rendering and says how it differs.
func drift(fsys fs.FS, p string, want []byte) string {
	got, err := fs.ReadFile(fsys, p)
	if errors.Is(err, fs.ErrNotExist) {
		return "the generated list is missing."
	}
	if err != nil {
		return fmt.Sprintf("cannot read the generated list: %v.", err)
	}
	if bytes.Equal(got, want) {
		return ""
	}
	have, wanted := listImports(got), listImports(want)
	var added, dropped []string
	for imp := range wanted {
		if !have[imp] {
			added = append(added, imp)
		}
	}
	for imp := range have {
		if !wanted[imp] {
			dropped = append(dropped, imp)
		}
	}
	sort.Strings(added)
	sort.Strings(dropped)
	if len(added) == 0 && len(dropped) == 0 {
		return "the generated list is stale."
	}
	return fmt.Sprintf("the generated list is stale (add: %s; drop: %s).", orNone(added), orNone(dropped))
}

// importPathOf returns the unquoted path of imp. imp.Path is a string literal
// the parser accepted, so unquoting cannot fail.
func importPathOf(imp *ast.ImportSpec) string {
	importPath, _ := strconv.Unquote(imp.Path.Value)
	return importPath
}

func listImports(src []byte) map[string]bool {
	imports := map[string]bool{}
	file, err := parser.ParseFile(token.NewFileSet(), "", src, parser.ImportsOnly)
	if err != nil {
		return imports
	}
	for _, imp := range file.Imports {
		imports[importPathOf(imp)] = true
	}
	return imports
}

func orNone(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ", ")
}

func (t Tree) underModules(dir string) bool { return t.relModules(dir) != dir }

// relModules returns dir relative to the modules directory that holds it.
func (t Tree) relModules(dir string) string {
	if rel, ok := strings.CutPrefix(dir, path.Join(t.Root, "modules")+"/"); ok {
		return rel
	}
	return dir
}

// listImport returns the import path of the list.
func (t Tree) listImport() string { return t.importPath(path.Dir(t.List)) }

// importPath returns the import path of the package in dir, which is under
// Root.
func (t Tree) importPath(dir string) string {
	if dir == t.Root {
		return t.ImportPrefix
	}
	return t.ImportPrefix + "/" + strings.TrimPrefix(dir, t.Root+"/")
}

// dirOf returns the directory of the package with importPath, if it is under
// Root.
func (t Tree) dirOf(importPath string) (string, bool) {
	rest, ok := strings.CutPrefix(importPath, t.ImportPrefix)
	if !ok || (rest != "" && rest[0] != '/') {
		return "", false
	}
	return path.Join(t.Root, rest), true
}
