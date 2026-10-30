// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package constructorcheck_test

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/analysis/passes/constructorcheck"
	"golang.org/x/tools/go/analysis"
)

func runAnalyzer(t *testing.T, src string) []analysis.Diagnostic {
	t.Helper()
	return runAnalyzerWithImports(t, src, nil)
}

// runAnalyzerWithImports runs the analyzer using a custom importer that
// resolves fake packages (e.g. Temporal client, router, scriptrt).
func runAnalyzerWithImports(t *testing.T, src string, extra map[string]*types.Package) []analysis.Diagnostic {
	t.Helper()
	diags, _ := runAnalyzerWithFacts(t, src, extra, nil)
	return diags
}

// runAnalyzerWithFacts runs the analyzer with support for importing and exporting
// cross-package facts. importedFacts simulates facts from upstream packages.
// Returns diagnostics and the facts exported by functions in the analyzed package.
func runAnalyzerWithFacts(
	t *testing.T,
	src string,
	extra map[string]*types.Package,
	importedFacts map[types.Object]*constructorcheck.SideEffectFact,
) ([]analysis.Diagnostic, map[types.Object]*constructorcheck.SideEffectFact) {
	t.Helper()
	return runAnalyzerWithPackageAndFacts(t, "test", src, extra, importedFacts)
}

func runAnalyzerWithPackage(
	t *testing.T,
	pkgPath string,
	src string,
) []analysis.Diagnostic {
	t.Helper()
	diags, _ := runAnalyzerWithPackageAndFacts(t, pkgPath, src, nil, nil)
	return diags
}

func runAnalyzerWithPackageAndFacts(
	t *testing.T,
	pkgPath string,
	src string,
	extra map[string]*types.Package,
	importedFacts map[types.Object]*constructorcheck.SideEffectFact,
) ([]analysis.Diagnostic, map[types.Object]*constructorcheck.SideEffectFact) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "test.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}

	imp := &overlayImporter{
		base:    importer.Default(),
		overlay: extra,
	}

	info := &types.Info{
		Types:      make(map[ast.Expr]types.TypeAndValue),
		Defs:       make(map[*ast.Ident]types.Object),
		Uses:       make(map[*ast.Ident]types.Object),
		Selections: make(map[*ast.SelectorExpr]*types.Selection),
	}
	cfg := &types.Config{Importer: imp}
	pkg, err := cfg.Check(pkgPath, fset, []*ast.File{f}, info)
	if err != nil {
		t.Fatal(err)
	}

	var diagnostics []analysis.Diagnostic
	exportedFacts := make(map[types.Object]*constructorcheck.SideEffectFact)

	pass := &analysis.Pass{
		Analyzer:   constructorcheck.Analyzer,
		Fset:       fset,
		Files:      []*ast.File{f},
		Pkg:        pkg,
		TypesInfo:  info,
		TypesSizes: types.SizesFor("gc", "amd64"),
		Report: func(d analysis.Diagnostic) {
			diagnostics = append(diagnostics, d)
		},
		ImportObjectFact: func(obj types.Object, fact analysis.Fact) bool {
			if importedFacts == nil {
				return false
			}
			if f, ok := importedFacts[obj]; ok {
				if sf, ok := fact.(*constructorcheck.SideEffectFact); ok {
					*sf = *f
					return true
				}
			}
			return false
		},
		ExportObjectFact: func(obj types.Object, fact analysis.Fact) {
			if sf, ok := fact.(*constructorcheck.SideEffectFact); ok {
				exported := *sf
				exportedFacts[obj] = &exported
			}
		},
	}

	if _, err := constructorcheck.Analyzer.Run(pass); err != nil {
		t.Fatal(err)
	}

	return diagnostics, exportedFacts
}

type overlayImporter struct {
	base    types.Importer
	overlay map[string]*types.Package
}

func (o *overlayImporter) Import(path string) (*types.Package, error) {
	if pkg, ok := o.overlay[path]; ok {
		return pkg, nil
	}
	return o.base.Import(path)
}

var temporalClientLeafTestMethods = []string{
	"CancelWorkflow",
	"CheckHealth",
	"CompleteActivity",
	"CompleteActivityByID",
	"CountWorkflow",
	"DescribeTaskQueue",
	"DescribeTaskQueueEnhanced",
	"DescribeWorkflow",
	"DescribeWorkflowExecution",
	"ExecuteWorkflow",
	"GetSearchAttributes",
	"GetWorkerBuildIdCompatibility",
	"GetWorkerTaskReachability",
	"GetWorkerVersioningRules",
	"GetWorkflowHistory",
	"ListArchivedWorkflow",
	"ListClosedWorkflow",
	"ListOpenWorkflow",
	"ListWorkflow",
	"QueryWorkflow",
	"QueryWorkflowWithOptions",
	"RecordActivityHeartbeat",
	"RecordActivityHeartbeatByID",
	"ResetWorkflowExecution",
	"ScanWorkflow",
	"SignalWithStartWorkflow",
	"SignalWorkflow",
	"TerminateWorkflow",
	"UpdateWithStartWorkflow",
	"UpdateWorkerBuildIdCompatibility",
	"UpdateWorkerVersioningRules",
	"UpdateWorkflow",
	"UpdateWorkflowExecutionOptions",
}

var temporalScheduleClientLeafTestMethods = []string{
	"Create",
	"List",
}

var temporalScheduleHandleLeafTestMethods = []string{
	"Backfill",
	"Delete",
	"Describe",
	"Pause",
	"Trigger",
	"Unpause",
	"Update",
}

var pgxDatabaseLeafTestMethods = []string{
	"Acquire", "AcquireAllIdle", "AcquireFunc",
	"Begin", "BeginTx",
	"Close", "Commit", "Rollback",
	"CopyFrom", "CopyTo",
	"Deallocate", "DeallocateAll",
	"Exec", "ExecBatch", "ExecParams", "ExecPrepared",
	"LoadType", "LoadTypes",
	"Ping", "Prepare",
	"Query", "QueryRow",
	"ReceiveMessage", "Release", "Reset",
	"SendBatch", "StartPipeline", "SyncConn", "WaitForNotification",
}

var sqlDatabaseLeafTestMethods = []string{
	"Begin", "BeginTx",
	"Close", "Commit", "Rollback",
	"Conn",
	"Exec", "ExecContext",
	"Ping", "PingContext",
	"Prepare", "PrepareContext",
	"Query", "QueryContext",
	"QueryRow", "QueryRowContext",
	"Raw",
}

func fakeTemporalClientPkg(internalPkg *types.Package) *types.Package {
	pkg := types.NewPackage("go.temporal.io/sdk/client", "client")

	scheduleClientType := internalPkg.Scope().Lookup("ScheduleClient").Type()

	methods := make([]*types.Func, 0, len(temporalClientLeafTestMethods)+1)
	for _, methodName := range temporalClientLeafTestMethods {
		methods = append(methods, types.NewFunc(token.NoPos, pkg, methodName, types.NewSignatureType(nil, nil, nil, nil, nil, false)))
	}
	methods = append(methods, types.NewFunc(token.NoPos, pkg, "ScheduleClient", types.NewSignatureType(
		nil, nil, nil, nil,
		types.NewTuple(types.NewVar(token.NoPos, nil, "", scheduleClientType)),
		false,
	)))

	iface := types.NewInterfaceType(methods, nil)
	iface.Complete()
	named := types.NewNamed(types.NewTypeName(token.NoPos, pkg, "Client", nil), iface, nil)
	pkg.Scope().Insert(named.Obj())
	pkg.MarkComplete()
	return pkg
}

func fakeTemporalInternalPkg() *types.Package {
	pkg := types.NewPackage("go.temporal.io/sdk/internal", "internal")

	handleMethodNames := append([]string{}, temporalScheduleHandleLeafTestMethods...)
	handleMethodNames = append(handleMethodNames, "GetID")
	handleMethods := make([]*types.Func, 0, len(handleMethodNames))
	for _, methodName := range handleMethodNames {
		handleMethods = append(handleMethods, types.NewFunc(token.NoPos, pkg, methodName, types.NewSignatureType(nil, nil, nil, nil, nil, false)))
	}
	handleIface := types.NewInterfaceType(handleMethods, nil)
	handleIface.Complete()
	handleNamed := types.NewNamed(types.NewTypeName(token.NoPos, pkg, "ScheduleHandle", nil), handleIface, nil)
	pkg.Scope().Insert(handleNamed.Obj())

	scMethods := []*types.Func{
		types.NewFunc(token.NoPos, pkg, "GetHandle", types.NewSignatureType(
			nil, nil, nil, nil,
			types.NewTuple(types.NewVar(token.NoPos, nil, "", handleNamed)),
			false,
		)),
	}
	for _, methodName := range temporalScheduleClientLeafTestMethods {
		scMethods = append(scMethods, types.NewFunc(token.NoPos, pkg, methodName, types.NewSignatureType(nil, nil, nil, nil, nil, false)))
	}
	scIface := types.NewInterfaceType(scMethods, nil)
	scIface.Complete()
	scNamed := types.NewNamed(types.NewTypeName(token.NoPos, pkg, "ScheduleClient", nil), scIface, nil)
	pkg.Scope().Insert(scNamed.Obj())

	pkg.MarkComplete()
	return pkg
}

// fakeRouterPkg builds a fake "github.com/dsx-ai-factory/remediation-orchestrator/sdk/router" package
// with a ServeMux interface that has route registration methods.
func fakeRouterPkg() *types.Package {
	pkg := types.NewPackage("github.com/dsx-ai-factory/remediation-orchestrator/sdk/router", "router")
	anyType := types.NewInterfaceType(nil, nil)
	anyType.Complete()

	methods := []*types.Func{
		types.NewFunc(token.NoPos, pkg, "Handle", types.NewSignatureType(
			nil, nil, nil,
			types.NewTuple(
				types.NewVar(token.NoPos, nil, "pattern", types.Typ[types.String]),
				types.NewVar(token.NoPos, nil, "handler", anyType),
			),
			nil, false,
		)),
		types.NewFunc(token.NoPos, pkg, "HandleFunc", types.NewSignatureType(
			nil, nil, nil,
			types.NewTuple(
				types.NewVar(token.NoPos, nil, "pattern", types.Typ[types.String]),
				types.NewVar(token.NoPos, nil, "handler", types.NewSignatureType(nil, nil, nil, nil, nil, false)),
			),
			nil, false,
		)),
	}

	iface := types.NewInterfaceType(methods, nil)
	iface.Complete()
	named := types.NewNamed(types.NewTypeName(token.NoPos, pkg, "ServeMux", nil), iface, nil)
	pkg.Scope().Insert(named.Obj())
	pkg.MarkComplete()
	return pkg
}

// fakeScriptrtPkg builds a fake "github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt" package
// with a RegisterFileSource function.
func fakeScriptrtPkg() *types.Package {
	pkg := types.NewPackage("github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt", "scriptrt")

	fn := types.NewFunc(token.NoPos, pkg, "RegisterFileSource", types.NewSignatureType(
		nil, nil, nil,
		types.NewTuple(types.NewVar(token.NoPos, nil, "name", types.Typ[types.String])),
		nil, false,
	))
	pkg.Scope().Insert(fn)
	pkg.MarkComplete()
	return pkg
}

func fakeContextImports() map[string]*types.Package {
	pkg := types.NewPackage("context", "context")
	contextIface := types.NewInterfaceType(nil, nil)
	contextIface.Complete()
	contextType := types.NewNamed(types.NewTypeName(token.NoPos, pkg, "Context", nil), contextIface, nil)
	anyType := types.NewInterfaceType(nil, nil)
	anyType.Complete()
	pkg.Scope().Insert(contextType.Obj())
	pkg.Scope().Insert(types.NewFunc(token.NoPos, pkg, "Background", types.NewSignatureType(
		nil, nil, nil, nil,
		types.NewTuple(types.NewVar(token.NoPos, nil, "ctx", contextType)),
		false,
	)))
	pkg.Scope().Insert(types.NewFunc(token.NoPos, pkg, "WithTimeout", types.NewSignatureType(
		nil, nil, nil,
		types.NewTuple(
			types.NewVar(token.NoPos, nil, "parent", contextType),
			types.NewVar(token.NoPos, nil, "timeout", types.Typ[types.Int]),
		),
		types.NewTuple(
			types.NewVar(token.NoPos, nil, "ctx", contextType),
			types.NewVar(token.NoPos, nil, "cancel", anyType),
		),
		false,
	)))
	pkg.MarkComplete()
	return map[string]*types.Package{"context": pkg}
}

func fakeFileIOImports() map[string]*types.Package {
	return map[string]*types.Package{
		"crypto/tls": fakeFunctionPkg("crypto/tls", "tls", "LoadX509KeyPair"),
		"os":         fakeFunctionPkg("os", "os", "ReadFile"),
	}
}

func fakeHTTPImports() map[string]*types.Package {
	return map[string]*types.Package{
		"net/http": fakeStructMethodPkg("net/http", "http", map[string][]string{
			"Client": {"Do"},
		}, "Get", "Head", "Post", "PostForm"),
	}
}

func fakeAtlassianJiraPkgs() map[string]*types.Package {
	internalPkg := types.NewPackage("github.com/ctreminiom/go-atlassian/v2/jira/internal", "internal")
	anyType := types.NewInterfaceType(nil, nil)
	anyType.Complete()
	info := types.NewFunc(token.NoPos, internalPkg, "Info", types.NewSignatureType(
		nil, nil, nil,
		types.NewTuple(types.NewVar(token.NoPos, nil, "ctx", anyType)),
		nil, false,
	))
	serverIface := types.NewInterfaceType([]*types.Func{info}, nil)
	serverIface.Complete()
	serverService := types.NewNamed(types.NewTypeName(token.NoPos, internalPkg, "ServerService", nil), serverIface, nil)
	internalPkg.Scope().Insert(serverService.Obj())
	internalPkg.MarkComplete()

	jiraPkg := types.NewPackage("github.com/ctreminiom/go-atlassian/v2/jira", "jira")
	clientStruct := types.NewStruct([]*types.Var{
		types.NewField(token.NoPos, jiraPkg, "Server", serverService, false),
	}, nil)
	client := types.NewNamed(types.NewTypeName(token.NoPos, jiraPkg, "Client", nil), clientStruct, nil)
	jiraPkg.Scope().Insert(client.Obj())
	jiraPkg.MarkComplete()

	return map[string]*types.Package{
		"github.com/ctreminiom/go-atlassian/v2/jira":          jiraPkg,
		"github.com/ctreminiom/go-atlassian/v2/jira/internal": internalPkg,
	}
}

func fakeFunctionPkg(pkgPath, pkgName string, funcNames ...string) *types.Package {
	pkg := types.NewPackage(pkgPath, pkgName)
	for _, funcName := range funcNames {
		pkg.Scope().Insert(types.NewFunc(token.NoPos, pkg, funcName, types.NewSignatureType(nil, nil, nil, nil, nil, false)))
	}
	pkg.MarkComplete()
	return pkg
}

func fakeStructMethodPkg(pkgPath, pkgName string, typeMethods map[string][]string, funcNames ...string) *types.Package {
	pkg := types.NewPackage(pkgPath, pkgName)
	for typeName, methodNames := range typeMethods {
		named := types.NewNamed(types.NewTypeName(token.NoPos, pkg, typeName, nil), types.NewStruct(nil, nil), nil)
		recv := types.NewVar(token.NoPos, pkg, strings.ToLower(typeName[:1]), types.NewPointer(named))
		for _, methodName := range methodNames {
			named.AddMethod(types.NewFunc(token.NoPos, pkg, methodName, types.NewSignatureType(recv, nil, nil, nil, nil, false)))
		}
		pkg.Scope().Insert(named.Obj())
	}
	for _, funcName := range funcNames {
		pkg.Scope().Insert(types.NewFunc(token.NoPos, pkg, funcName, types.NewSignatureType(nil, nil, nil, nil, nil, false)))
	}
	pkg.MarkComplete()
	return pkg
}

func fakeInterfaceMethodPkg(pkgPath, pkgName string, typeMethods map[string][]string, funcNames ...string) *types.Package {
	pkg := types.NewPackage(pkgPath, pkgName)
	for typeName, methodNames := range typeMethods {
		methods := make([]*types.Func, 0, len(methodNames))
		for _, methodName := range methodNames {
			methods = append(methods, types.NewFunc(token.NoPos, pkg, methodName, types.NewSignatureType(nil, nil, nil, nil, nil, false)))
		}
		iface := types.NewInterfaceType(methods, nil)
		iface.Complete()
		named := types.NewNamed(types.NewTypeName(token.NoPos, pkg, typeName, nil), iface, nil)
		pkg.Scope().Insert(named.Obj())
	}
	for _, funcName := range funcNames {
		pkg.Scope().Insert(types.NewFunc(token.NoPos, pkg, funcName, types.NewSignatureType(nil, nil, nil, nil, nil, false)))
	}
	pkg.MarkComplete()
	return pkg
}

func fakeDatabasePkgs() map[string]*types.Package {
	pgxPoolMethods := append([]string{}, pgxDatabaseLeafTestMethods...)
	pgxPoolMethods = append(pgxPoolMethods, "Config", "Stat")
	sqlDBMethods := append([]string{}, sqlDatabaseLeafTestMethods...)
	sqlDBMethods = append(sqlDBMethods, "Stats")

	return map[string]*types.Package{
		"github.com/jackc/pgx/v5/pgxpool": fakeStructMethodPkg("github.com/jackc/pgx/v5/pgxpool", "pgxpool", map[string][]string{
			"Pool": pgxPoolMethods,
			"Conn": pgxDatabaseLeafTestMethods,
		}, "New", "NewWithConfig"),
		"github.com/jackc/pgx/v5": fakeStructMethodPkg("github.com/jackc/pgx/v5", "pgx", map[string][]string{
			"Conn": pgxDatabaseLeafTestMethods,
			"Tx":   pgxDatabaseLeafTestMethods,
		}, "Connect", "ConnectConfig", "ConnectWithOptions"),
		"github.com/jackc/pgx/v5/pgconn": fakeStructMethodPkg("github.com/jackc/pgx/v5/pgconn", "pgconn", map[string][]string{
			"PgConn": pgxDatabaseLeafTestMethods,
		}, "Connect", "ConnectConfig", "ConnectWithOptions"),
		"database/sql": fakeStructMethodPkg("database/sql", "sql", map[string][]string{
			"DB":   sqlDBMethods,
			"Tx":   sqlDatabaseLeafTestMethods,
			"Conn": sqlDatabaseLeafTestMethods,
			"Stmt": sqlDatabaseLeafTestMethods,
		}, "Open", "OpenDB"),
	}
}

func TestClean(t *testing.T) {
	src := `package clean

type Module struct{ name string }

func NewModule(name string) *Module {
	return &Module{name: name}
}
`
	diags := runAnalyzer(t, src)
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics, got %d: %v", len(diags), diags)
	}
}

func TestHandleFunc(t *testing.T) {
	routerPkg := fakeRouterPkg()
	src := `package routereg

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"

type Module struct{}

func NewModule(mux router.ServeMux) *Module {
	mux.HandleFunc("/api/v1/test", func() {})
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router": routerPkg,
	})
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "HTTP routes") {
		t.Errorf("expected diagnostic about HTTP routes, got: %s", diags[0].Message)
	}
}

func TestHandle(t *testing.T) {
	routerPkg := fakeRouterPkg()
	src := `package routereg

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"

type Module struct{}

func NewModule(mux router.ServeMux) *Module {
	mux.Handle("/api/v1/test", nil)
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router": routerPkg,
	})
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "HTTP routes") {
		t.Errorf("expected diagnostic about HTTP routes, got: %s", diags[0].Message)
	}
}

func TestGoroutine(t *testing.T) {
	src := `package goroutine

type Module struct{}

func NewModule() *Module {
	go func() {}()
	return &Module{}
}
`
	diags := runAnalyzer(t, src)
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "goroutine") {
		t.Errorf("expected diagnostic about goroutines, got: %s", diags[0].Message)
	}
}

func TestNotNewModule(t *testing.T) {
	src := `package notnewmodule

type Module struct{}
type Runner interface{ Start(interface{}) }

func Setup(r Runner) *Module {
	r.Start(nil)
	go func() {}()
	return &Module{}
}
`
	diags := runAnalyzer(t, src)
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics for non-NewModule function, got %d: %v", len(diags), diags)
	}
}

func TestInitializerPattern(t *testing.T) {
	src := `package initializerpattern

type Module struct{}
type Registry interface{ RegisterModule(string, interface{}) }

func NewModule(r Registry) *Module {
	m := &Module{}
	r.RegisterModule("example", m)
	return m
}
`
	diags := runAnalyzer(t, src)
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics for RegisterModule pattern, got %d: %v", len(diags), diags)
	}
}

func TestLocalClientInitializationNamesNotFlagged(t *testing.T) {
	src := `package localclient

type Module struct{}
type Registry interface {
	NewClient()
	NewFromConfig()
	CreateClient()
	GetAPIVersion()
}

func LoadDefaultConfig() {}
func NewClient() {}
func NewFromConfig() {}
func CreateClient() {}
func GetAPIVersion() {}

func NewModule(r Registry) *Module {
	LoadDefaultConfig()
	NewClient()
	NewFromConfig()
	CreateClient()
	GetAPIVersion()
	r.NewClient()
	r.NewFromConfig()
	r.CreateClient()
	r.GetAPIVersion()
	return &Module{}
}
`
	diags := runAnalyzer(t, src)
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics for local client initialization names, got %d: %v", len(diags), diags)
	}
}

func TestUnlistedImportedNewFromConfigNotFlagged(t *testing.T) {
	src := `package unlistedclient

import "example.com/sdk/service/custom"

type Module struct{}

func NewModule() *Module {
	custom.NewFromConfig()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"example.com/sdk/service/custom": fakeFunctionPkg("example.com/sdk/service/custom", "custom", "NewFromConfig"),
	})
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics for unlisted NewFromConfig import, got %d: %v", len(diags), diags)
	}
}

func TestRegisterFileSource(t *testing.T) {
	scriptrtPkg := fakeScriptrtPkg()
	src := `package filesource

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"

type Module struct{}

func NewModule() *Module {
	scriptrt.RegisterFileSource("source")
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt": scriptrtPkg,
	})
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "RegisterFileSource") {
		t.Errorf("expected diagnostic about RegisterFileSource, got: %s", diags[0].Message)
	}
}

func TestContextBackgroundInNewModule(t *testing.T) {
	src := `package backgroundctx

import "context"

type Module struct{}

func NewModule() *Module {
	context.Background()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, fakeContextImports())
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "background context") {
		t.Errorf("expected diagnostic about background context, got: %s", diags[0].Message)
	}
}

func TestContextBackgroundInsideWithTimeoutInNewModule(t *testing.T) {
	src := `package backgroundtimeout

import "context"

type Module struct{}

func NewModule() *Module {
	ctx, cancel := context.WithTimeout(context.Background(), 1)
	_ = ctx
	_ = cancel
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, fakeContextImports())
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "background context") {
		t.Errorf("expected diagnostic about background context, got: %s", diags[0].Message)
	}
}

func TestContextBackgroundThroughHelper(t *testing.T) {
	src := `package backgroundhelper

import "context"

type Module struct{}

func buildContext() {
	context.Background()
}

func NewModule() *Module {
	buildContext()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, fakeContextImports())
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "background context") {
		t.Errorf("expected diagnostic about background context, got: %s", diags[0].Message)
	}
	if !strings.Contains(diags[0].Message, "via buildContext") {
		t.Errorf("expected '(via buildContext)' in message, got: %s", diags[0].Message)
	}
}

func TestContextBackgroundInVarInitializer(t *testing.T) {
	src := `package backgroundvar

import "context"

var _ = context.Background()
`
	diags := runAnalyzerWithImports(t, src, fakeContextImports())
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "background context") {
		t.Errorf("expected diagnostic about background context, got: %s", diags[0].Message)
	}
}

func TestUnlistedBackgroundFunctionNotFlagged(t *testing.T) {
	src := `package unrelatedbackground

import otherctx "example.com/context"

type Module struct{}

func NewModule() *Module {
	otherctx.Background()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"example.com/context": fakeFunctionPkg("example.com/context", "context", "Background"),
	})
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics for unlisted Background import, got %d: %v", len(diags), diags)
	}
}

func TestContextBackgroundOutsideConstructorNotFlagged(t *testing.T) {
	src := `package backgroundruntime

import "context"

type Module struct{}

func runtimeOnly() {
	context.Background()
}
`
	diags := runAnalyzerWithImports(t, src, fakeContextImports())
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics for runtime-only background context, got %d: %v", len(diags), diags)
	}
}

func TestContextBackgroundIgnoredHelperDoesNotPropagate(t *testing.T) {
	src := `package backgroundignored

import "context"

type Module struct{}

func legacyContext() {
	//constructorcheck:ignore
	context.Background()
}

func NewModule() *Module {
	legacyContext()
	return &Module{}
}
`
	diags, exported := runAnalyzerWithFacts(t, src, fakeContextImports(), nil)
	if len(diags) != 0 {
		t.Errorf("expected ignored helper not to propagate diagnostics, got %d: %v", len(diags), diags)
	}
	if len(exported) != 0 {
		t.Fatalf("expected no exported facts with ignored helper, got %d", len(exported))
	}
}

func TestFileReadInNewModule(t *testing.T) {
	src := `package fileread

import "os"

type Module struct{}

func NewModule() *Module {
	os.ReadFile()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, fakeFileIOImports())
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "read files") {
		t.Errorf("expected diagnostic about file reads, got: %s", diags[0].Message)
	}
}

func TestFileReadThroughHelper(t *testing.T) {
	src := `package filereadhelper

import "os"

type Module struct{}

func loadConfig() {
	os.ReadFile()
}

func NewModule() *Module {
	loadConfig()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, fakeFileIOImports())
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "read files") {
		t.Errorf("expected diagnostic about file reads, got: %s", diags[0].Message)
	}
	if !strings.Contains(diags[0].Message, "via loadConfig") {
		t.Errorf("expected '(via loadConfig)' in message, got: %s", diags[0].Message)
	}
}

func TestTLSKeyPairLoadInNewModule(t *testing.T) {
	src := `package tlskeypair

import "crypto/tls"

type Module struct{}

func NewModule() *Module {
	tls.LoadX509KeyPair()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, fakeFileIOImports())
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "TLS certificate") {
		t.Errorf("expected diagnostic about TLS certificate file loading, got: %s", diags[0].Message)
	}
}

func TestHTTPExternalCallLeaves(t *testing.T) {
	src := `package httpcalls

import "net/http"

type Module struct{}

func NewModule() *Module {
	var client *http.Client
	client.Do()
	http.Get()
	http.Head()
	http.Post()
	http.PostForm()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, fakeHTTPImports())
	if len(diags) != 5 {
		t.Fatalf("expected 5 diagnostics, got %d: %v", len(diags), diags)
	}
	for _, diag := range diags {
		if !strings.Contains(diag.Message, "external HTTP service") {
			t.Errorf("expected diagnostic about external HTTP service calls, got: %s", diag.Message)
		}
	}
}

func TestHTTPClientAllocationNotFlagged(t *testing.T) {
	src := `package httpallocation

import "net/http"

type Module struct{}

func NewModule() *Module {
	_ = &http.Client{}
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, fakeHTTPImports())
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics for HTTP client allocation, got %d: %v", len(diags), diags)
	}
}

func TestAzureCredentialGetTokenInNewModule(t *testing.T) {
	src := `package azuretoken

import "github.com/Azure/azure-sdk-for-go/sdk/azidentity"

type Module struct{}

func NewModule() *Module {
	var cred *azidentity.ClientSecretCredential
	cred.GetToken()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/Azure/azure-sdk-for-go/sdk/azidentity": fakeStructMethodPkg("github.com/Azure/azure-sdk-for-go/sdk/azidentity", "azidentity", map[string][]string{
			"ClientSecretCredential": {"GetToken"},
		}),
	})
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "Azure token") {
		t.Errorf("expected diagnostic about Azure token fetch, got: %s", diags[0].Message)
	}
}

func TestNewLeafRuleNamesFromUnrelatedPackagesNotFlagged(t *testing.T) {
	src := `package unrelatedleaves

import (
	otheraz "example.com/azidentity"
	otherhttp "example.com/http"
	otheros "example.com/os"
	othertls "example.com/tls"
)

type Module struct{}

func NewModule() *Module {
	otheros.ReadFile()
	othertls.LoadX509KeyPair()
	otherhttp.Get()
	var client *otherhttp.Client
	client.Do()
	var cred *otheraz.ClientSecretCredential
	cred.GetToken()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"example.com/azidentity": fakeStructMethodPkg("example.com/azidentity", "azidentity", map[string][]string{
			"ClientSecretCredential": {"GetToken"},
		}),
		"example.com/http": fakeStructMethodPkg("example.com/http", "http", map[string][]string{
			"Client": {"Do"},
		}, "Get"),
		"example.com/os":  fakeFunctionPkg("example.com/os", "os", "ReadFile"),
		"example.com/tls": fakeFunctionPkg("example.com/tls", "tls", "LoadX509KeyPair"),
	})
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics for unrelated packages with matching names, got %d: %v", len(diags), diags)
	}
}

func TestNewLeafRulesOutsideConstructorNotFlagged(t *testing.T) {
	src := `package runtimeleaves

import (
	"crypto/tls"
	"net/http"
	"os"
)

type Module struct{}

func runtimeOnly() {
	os.ReadFile()
	tls.LoadX509KeyPair()
	var client *http.Client
	client.Do()
	http.Get()
}
`
	imports := fakeFileIOImports()
	for path, pkg := range fakeHTTPImports() {
		imports[path] = pkg
	}
	diags := runAnalyzerWithImports(t, src, imports)
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics for runtime-only leaf calls, got %d: %v", len(diags), diags)
	}
}

func TestNewLeafRulesIgnoredHelperDoesNotPropagate(t *testing.T) {
	src := `package ignorednewleaves

import "os"

type Module struct{}

func loadLegacyConfig() {
	//constructorcheck:ignore
	os.ReadFile()
}

func NewModule() *Module {
	loadLegacyConfig()
	return &Module{}
}
`
	diags, exported := runAnalyzerWithFacts(t, src, fakeFileIOImports(), nil)
	if len(diags) != 0 {
		t.Errorf("expected ignored helper not to propagate diagnostics, got %d: %v", len(diags), diags)
	}
	if len(exported) != 0 {
		t.Fatalf("expected no exported facts with ignored helper, got %d", len(exported))
	}
}

func TestDatabaseReceiverLeaves(t *testing.T) {
	tests := []struct {
		pkgPath  string
		typeName string
		methods  []string
	}{
		{pkgPath: "github.com/jackc/pgx/v5/pgxpool", typeName: "Pool", methods: pgxDatabaseLeafTestMethods},
		{pkgPath: "github.com/jackc/pgx/v5/pgxpool", typeName: "Conn", methods: pgxDatabaseLeafTestMethods},
		{pkgPath: "github.com/jackc/pgx/v5", typeName: "Conn", methods: pgxDatabaseLeafTestMethods},
		{pkgPath: "github.com/jackc/pgx/v5", typeName: "Tx", methods: pgxDatabaseLeafTestMethods},
		{pkgPath: "github.com/jackc/pgx/v5/pgconn", typeName: "PgConn", methods: pgxDatabaseLeafTestMethods},
		{pkgPath: "database/sql", typeName: "DB", methods: sqlDatabaseLeafTestMethods},
		{pkgPath: "database/sql", typeName: "Tx", methods: sqlDatabaseLeafTestMethods},
		{pkgPath: "database/sql", typeName: "Conn", methods: sqlDatabaseLeafTestMethods},
		{pkgPath: "database/sql", typeName: "Stmt", methods: sqlDatabaseLeafTestMethods},
	}
	for _, tt := range tests {
		for _, methodName := range tt.methods {
			t.Run(tt.pkgPath+"_"+tt.typeName+"_"+methodName, func(t *testing.T) {
				src := `package database

import db "` + tt.pkgPath + `"

type Module struct{}

func NewModule(target *db.` + tt.typeName + `) *Module {
	target.` + methodName + `()
	return &Module{}
}
`
				diags := runAnalyzerWithImports(t, src, fakeDatabasePkgs())
				if len(diags) != 1 {
					t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
				}
				if !strings.Contains(diags[0].Message, "database") {
					t.Errorf("expected diagnostic about database access, got: %s", diags[0].Message)
				}
			})
		}
	}
}

func TestDatabaseConnectionConstructors(t *testing.T) {
	tests := []struct {
		pkgPath  string
		funcName string
	}{
		{pkgPath: "database/sql", funcName: "Open"},
		{pkgPath: "database/sql", funcName: "OpenDB"},
		{pkgPath: "github.com/jackc/pgx/v5/pgxpool", funcName: "New"},
		{pkgPath: "github.com/jackc/pgx/v5/pgxpool", funcName: "NewWithConfig"},
		{pkgPath: "github.com/jackc/pgx/v5", funcName: "Connect"},
		{pkgPath: "github.com/jackc/pgx/v5", funcName: "ConnectConfig"},
		{pkgPath: "github.com/jackc/pgx/v5", funcName: "ConnectWithOptions"},
		{pkgPath: "github.com/jackc/pgx/v5/pgconn", funcName: "Connect"},
		{pkgPath: "github.com/jackc/pgx/v5/pgconn", funcName: "ConnectConfig"},
		{pkgPath: "github.com/jackc/pgx/v5/pgconn", funcName: "ConnectWithOptions"},
	}
	for _, tt := range tests {
		t.Run(tt.pkgPath+"_"+tt.funcName, func(t *testing.T) {
			src := `package database

import db "` + tt.pkgPath + `"

type Module struct{}

func NewModule() *Module {
	db.` + tt.funcName + `()
	return &Module{}
}
`
			diags := runAnalyzerWithImports(t, src, fakeDatabasePkgs())
			if len(diags) != 1 {
				t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
			}
			if !strings.Contains(diags[0].Message, "database connection") {
				t.Errorf("expected diagnostic about database connection initialization, got: %s", diags[0].Message)
			}
		})
	}
}

func TestDatabasePGXTxQueryRowTransitive(t *testing.T) {
	src := `package database

import "github.com/jackc/pgx/v5"

type Module struct{}

func readFromDB(tx pgx.Tx) {
	tx.QueryRow()
}

func NewModule(tx pgx.Tx) *Module {
	readFromDB(tx)
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, fakeDatabasePkgs())
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "database") || !strings.Contains(diags[0].Message, "via readFromDB") {
		t.Errorf("expected transitive database diagnostic via readFromDB, got: %s", diags[0].Message)
	}
}

func TestLocalDatabaseNamesNotFlagged(t *testing.T) {
	src := `package localdatabase

type Module struct{}
type LocalDB interface {
	Exec()
	Query()
	QueryRow()
	Open()
}
type Local struct{}

func (Local) Exec() {}
func (Local) Query() {}
func (Local) QueryRow() {}
func Open() {}

func NewModule(db LocalDB, local Local) *Module {
	db.Exec()
	db.Query()
	db.QueryRow()
	db.Open()
	local.Exec()
	Open()
	return &Module{}
}
`
	diags := runAnalyzer(t, src)
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics for local database-like names, got %d: %v", len(diags), diags)
	}
}

func TestPassiveDatabaseMethodsNotFlagged(t *testing.T) {
	src := `package database

import (
	"database/sql"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Module struct{}

func NewModule(pool *pgxpool.Pool, db *sql.DB) *Module {
	pool.Config()
	pool.Stat()
	db.Stats()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, fakeDatabasePkgs())
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics for passive database methods, got %d: %v", len(diags), diags)
	}
}

func TestDatabaseFactsExportWithoutConstructorReport(t *testing.T) {
	src := `package database

import "github.com/jackc/pgx/v5/pgxpool"

func configure(pool *pgxpool.Pool) {
	pool.Exec()
}
`
	diags, facts := runAnalyzerWithFacts(t, src, fakeDatabasePkgs(), nil)
	if len(diags) != 0 {
		t.Fatalf("expected no diagnostics outside constructors, got %d: %v", len(diags), diags)
	}
	found := false
	for obj, fact := range facts {
		if obj.Name() == "configure" && strings.Contains(fact.Message, "database") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected exported database side-effect fact for configure, got: %v", facts)
	}
}

func TestAtlassianServerInfo(t *testing.T) {
	src := `package jirainfo

import atlassianjira "github.com/ctreminiom/go-atlassian/v2/jira"

type Module struct{}

func NewModule(client *atlassianjira.Client) *Module {
	client.Server.Info(nil)
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, fakeAtlassianJiraPkgs())
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "external Jira service") {
		t.Errorf("expected diagnostic about external Jira service, got: %s", diags[0].Message)
	}
}

func TestAWSLoadDefaultConfig(t *testing.T) {
	src := `package awsconfig

import "github.com/aws/aws-sdk-go-v2/config"

type Module struct{}

func NewModule() *Module {
	config.LoadDefaultConfig()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/aws/aws-sdk-go-v2/config": fakeFunctionPkg("github.com/aws/aws-sdk-go-v2/config", "config", "LoadDefaultConfig"),
	})
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "AWS config") {
		t.Errorf("expected diagnostic about AWS config, got: %s", diags[0].Message)
	}
}

func TestAWSServiceNewFromConfig(t *testing.T) {
	tests := []struct {
		pkgPath string
		pkgName string
	}{
		{pkgPath: "github.com/aws/aws-sdk-go-v2/service/sts", pkgName: "sts"},
		{pkgPath: "github.com/aws/aws-sdk-go-v2/service/ec2", pkgName: "ec2"},
		{pkgPath: "github.com/aws/aws-sdk-go-v2/service/support", pkgName: "support"},
		{pkgPath: "github.com/aws/aws-sdk-go-v2/service/health", pkgName: "health"},
		{pkgPath: "github.com/aws/aws-sdk-go-v2/service/autoscaling", pkgName: "autoscaling"},
		{pkgPath: "github.com/aws/aws-sdk-go-v2/service/s3", pkgName: "s3"},
	}
	for _, tt := range tests {
		t.Run(tt.pkgName, func(t *testing.T) {
			src := `package awsclient

import svc "` + tt.pkgPath + `"

type Module struct{}

func NewModule() *Module {
	svc.NewFromConfig()
	return &Module{}
}
`
			diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
				tt.pkgPath: fakeFunctionPkg(tt.pkgPath, tt.pkgName, "NewFromConfig"),
			})
			if len(diags) != 1 {
				t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
			}
			if !strings.Contains(diags[0].Message, "AWS client") {
				t.Errorf("expected diagnostic about AWS client, got: %s", diags[0].Message)
			}
		})
	}
}

func TestGCSClientConstructors(t *testing.T) {
	src := `package gcsclient

import (
	credentials "cloud.google.com/go/iam/credentials/apiv1"
	"cloud.google.com/go/storage"
)

type Module struct{}

func NewModule() *Module {
	storage.NewClient()
	credentials.NewIamCredentialsClient()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"cloud.google.com/go/storage":               fakeFunctionPkg("cloud.google.com/go/storage", "storage", "NewClient"),
		"cloud.google.com/go/iam/credentials/apiv1": fakeFunctionPkg("cloud.google.com/go/iam/credentials/apiv1", "credentials", "NewIamCredentialsClient"),
	})
	if len(diags) != 2 {
		t.Fatalf("expected 2 diagnostics, got %d: %v", len(diags), diags)
	}
	for _, diag := range diags {
		if !strings.Contains(diag.Message, "GCS") {
			t.Errorf("expected diagnostic about GCS client initialization, got: %s", diag.Message)
		}
	}
}

func TestGCPComputeClientConstructors(t *testing.T) {
	tests := []struct {
		funcName string
	}{
		{funcName: "NewInstancesRESTClient"},
		{funcName: "NewZoneOperationsRESTClient"},
		{funcName: "NewReservationsRESTClient"},
		{funcName: "NewReservationBlocksRESTClient"},
		{funcName: "NewReservationSubBlocksRESTClient"},
	}
	for _, tt := range tests {
		t.Run(tt.funcName, func(t *testing.T) {
			src := `package gcpcompute

import compute "cloud.google.com/go/compute/apiv1"

type Module struct{}

func NewModule() *Module {
	compute.` + tt.funcName + `()
	return &Module{}
}
`
			diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
				"cloud.google.com/go/compute/apiv1": fakeFunctionPkg("cloud.google.com/go/compute/apiv1", "compute", tt.funcName),
			})
			if len(diags) != 1 {
				t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
			}
			if !strings.Contains(diags[0].Message, "GCP client") {
				t.Errorf("expected diagnostic about GCP client initialization, got: %s", diags[0].Message)
			}
		})
	}
}

func TestGCPComputeClientConstructorThroughHelper(t *testing.T) {
	src := `package gcpcomputehelper

import compute "cloud.google.com/go/compute/apiv1"

type Module struct{}

func buildInstancesClient() {
	compute.NewInstancesRESTClient()
}

func NewModule() *Module {
	buildInstancesClient()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"cloud.google.com/go/compute/apiv1": fakeFunctionPkg("cloud.google.com/go/compute/apiv1", "compute", "NewInstancesRESTClient"),
	})
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "GCP client") {
		t.Errorf("expected diagnostic about GCP client initialization, got: %s", diags[0].Message)
	}
	if !strings.Contains(diags[0].Message, "via buildInstancesClient") {
		t.Errorf("expected '(via buildInstancesClient)' in message, got: %s", diags[0].Message)
	}
}

func TestUnlistedGCPComputeShapedImportsNotFlagged(t *testing.T) {
	src := `package unrelatedgcpcompute

import compute "example.com/compute/apiv1"

type Module struct{}

func NewModule() *Module {
	compute.NewInstancesRESTClient()
	compute.NewZoneOperationsRESTClient()
	compute.NewReservationsRESTClient()
	compute.NewReservationBlocksRESTClient()
	compute.NewReservationSubBlocksRESTClient()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"example.com/compute/apiv1": fakeFunctionPkg(
			"example.com/compute/apiv1",
			"compute",
			"NewInstancesRESTClient",
			"NewZoneOperationsRESTClient",
			"NewReservationsRESTClient",
			"NewReservationBlocksRESTClient",
			"NewReservationSubBlocksRESTClient",
		),
	})
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics for unlisted GCP compute-shaped imports, got %d: %v", len(diags), diags)
	}
}

func TestOCIGetConfig(t *testing.T) {
	src := `package ociconfig

import "github.com/dsx-ai-factory/remediation-orchestrator/modules/oci"

type Module struct{}
type ModuleConfig struct{ oci.BaseModuleConfig }

func NewModule(mc *ModuleConfig) *Module {
	mc.GetOCIConfig()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/dsx-ai-factory/remediation-orchestrator/modules/oci": fakeStructMethodPkg("github.com/dsx-ai-factory/remediation-orchestrator/modules/oci", "oci", map[string][]string{
			"BaseModuleConfig": {"GetOCIConfig"},
		}),
	})
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "OCI config") {
		t.Errorf("expected diagnostic about OCI config, got: %s", diags[0].Message)
	}
}

func TestOCIClientConstructors(t *testing.T) {
	tests := []struct {
		pkgPath  string
		pkgName  string
		funcName string
	}{
		{pkgPath: "github.com/oracle/oci-go-sdk/v65/core", pkgName: "core", funcName: "NewComputeClientWithConfigurationProvider"},
		{pkgPath: "github.com/oracle/oci-go-sdk/v65/cims", pkgName: "cims", funcName: "NewIncidentClientWithConfigurationProvider"},
		{pkgPath: "github.com/oracle/oci-go-sdk/v65/objectstorage", pkgName: "objectstorage", funcName: "NewObjectStorageClientWithConfigurationProvider"},
	}
	for _, tt := range tests {
		t.Run(tt.pkgName, func(t *testing.T) {
			src := `package ociclient

import svc "` + tt.pkgPath + `"

type Module struct{}

func NewModule() *Module {
	svc.` + tt.funcName + `()
	return &Module{}
}
`
			diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
				tt.pkgPath: fakeFunctionPkg(tt.pkgPath, tt.pkgName, tt.funcName),
			})
			if len(diags) != 1 {
				t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
			}
			if !strings.Contains(diags[0].Message, "OCI client") {
				t.Errorf("expected diagnostic about OCI client initialization, got: %s", diags[0].Message)
			}
		})
	}
}

func TestOCIClientConstructorThroughHelper(t *testing.T) {
	src := `package ocihelper

import "github.com/oracle/oci-go-sdk/v65/core"

type Module struct{}

func buildComputeClient() {
	core.NewComputeClientWithConfigurationProvider()
}

func NewModule() *Module {
	buildComputeClient()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/oracle/oci-go-sdk/v65/core": fakeFunctionPkg("github.com/oracle/oci-go-sdk/v65/core", "core", "NewComputeClientWithConfigurationProvider"),
	})
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "OCI client") {
		t.Errorf("expected diagnostic about OCI client initialization, got: %s", diags[0].Message)
	}
	if !strings.Contains(diags[0].Message, "via buildComputeClient") {
		t.Errorf("expected '(via buildComputeClient)' in message, got: %s", diags[0].Message)
	}
}

func TestJiraConnectionClientConstructors(t *testing.T) {
	src := `package jira

type Module struct{}
type ConnectionConfig struct{}

func (cfg *ConnectionConfig) GetAPIVersion() {}
func (cfg *ConnectionConfig) CreateClient() {}

func NewModule(cfg *ConnectionConfig) *Module {
	cfg.GetAPIVersion()
	cfg.CreateClient()
	return &Module{}
}
`
	diags := runAnalyzerWithPackage(t, "github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian/jira", src)
	if len(diags) != 2 {
		t.Fatalf("expected 2 diagnostics, got %d: %v", len(diags), diags)
	}
	var hasVersion, hasClient bool
	for _, diag := range diags {
		if strings.Contains(diag.Message, "Jira API version") {
			hasVersion = true
		}
		if strings.Contains(diag.Message, "Jira client") {
			hasClient = true
		}
	}
	if !hasVersion || !hasClient {
		t.Errorf("expected diagnostics about Jira API version and client initialization, got: %v", diags)
	}
}

func TestNewClientInModulePackage(t *testing.T) {
	src := `package widget

type Module struct{}

func (Module) NewClient() {}

func NewClient() {}

func NewModule() *Module {
	NewClient()
	Module{}.NewClient()
	return &Module{}
}
`
	// Module packages of another Go module, such as a private repository
	// that links these modules, follow the same rule.
	for _, pkgPath := range []string{
		"github.com/dsx-ai-factory/remediation-orchestrator/modules/widget",
		"example.com/private/modules/widget",
	} {
		t.Run(pkgPath, func(t *testing.T) {
			diags := runAnalyzerWithPackage(t, pkgPath, src)
			if len(diags) != 1 {
				t.Fatalf("expected 1 diagnostic for the package-level NewClient only, got %d: %v", len(diags), diags)
			}
			if !strings.Contains(diags[0].Message, "must not initialize a client") {
				t.Errorf("expected diagnostic about client initialization, got: %s", diags[0].Message)
			}
		})
	}
}

func TestLocalOCIShapedNamesNotFlagged(t *testing.T) {
	src := `package localoci

type Module struct{}
type Config struct{}

func (c *Config) GetOCIConfig() {}
func NewComputeClientWithConfigurationProvider() {}

func NewModule(c *Config) *Module {
	c.GetOCIConfig()
	NewComputeClientWithConfigurationProvider()
	return &Module{}
}
`
	diags := runAnalyzer(t, src)
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics for local OCI-shaped names, got %d: %v", len(diags), diags)
	}
}

func TestUnlistedOCIShapedImportsNotFlagged(t *testing.T) {
	src := `package unrelatedoci

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/entrypointpoller"
	core "example.com/oracle/core"
)

type Module struct{}

func NewModule() *Module {
	core.NewComputeClientWithConfigurationProvider()
	entrypointpoller.New()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/dsx-ai-factory/remediation-orchestrator/sdk/entrypointpoller": fakeFunctionPkg("github.com/dsx-ai-factory/remediation-orchestrator/sdk/entrypointpoller", "entrypointpoller", "New"),
		"example.com/oracle/core": fakeFunctionPkg("example.com/oracle/core", "core", "NewComputeClientWithConfigurationProvider"),
	})
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics for unlisted OCI-shaped imports, got %d: %v", len(diags), diags)
	}
}

func TestMultipleSideEffects(t *testing.T) {
	routerPkg := fakeRouterPkg()
	src := `package multi

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"

type Module struct{}

func NewModule(mux router.ServeMux) *Module {
	mux.HandleFunc("/health", func() {})
	go func() {}()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router": routerPkg,
	})
	if len(diags) != 2 {
		t.Errorf("expected 2 diagnostics, got %d: %v", len(diags), diags)
	}
}

func TestCleanNew(t *testing.T) {
	src := `package clean

type Module struct{ name string }

func New(name string) *Module { return &Module{name: name} }
`
	diags := runAnalyzer(t, src)
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics, got %d: %v", len(diags), diags)
	}
}

func TestNewWithSideEffects(t *testing.T) {
	routerPkg := fakeRouterPkg()
	src := `package newsideeffect

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"

type Module struct{}

func New(mux router.ServeMux) *Module {
	mux.HandleFunc("/api", func() {})
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router": routerPkg,
	})
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "HTTP routes") {
		t.Errorf("expected diagnostic about HTTP routes, got: %s", diags[0].Message)
	}
}

func TestTemporalClientLeafMethods(t *testing.T) {
	internalPkg := fakeTemporalInternalPkg()
	clientPkg := fakeTemporalClientPkg(internalPkg)

	for _, methodName := range temporalClientLeafTestMethods {
		t.Run(methodName, func(t *testing.T) {
			src := `package temporalclient

import "go.temporal.io/sdk/client"

type Module struct{}

func NewModule(c client.Client) *Module {
	c.` + methodName + `()
	return &Module{}
}
`
			diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
				"go.temporal.io/sdk/client":   clientPkg,
				"go.temporal.io/sdk/internal": internalPkg,
			})
			if len(diags) != 1 {
				t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
			}
			if !strings.Contains(diags[0].Message, "Temporal client") {
				t.Errorf("expected diagnostic about Temporal client, got: %s", diags[0].Message)
			}
		})
	}
}

func TestTemporalClientTransitiveSignalWorkflow(t *testing.T) {
	internalPkg := fakeTemporalInternalPkg()
	clientPkg := fakeTemporalClientPkg(internalPkg)
	src := `package temporalclient

import "go.temporal.io/sdk/client"

type Module struct{}

func startPersistentWorkflow(c client.Client) {
	c.SignalWorkflow()
}

func NewModule(c client.Client) *Module {
	startPersistentWorkflow(c)
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"go.temporal.io/sdk/client":   clientPkg,
		"go.temporal.io/sdk/internal": internalPkg,
	})
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "Temporal client") || !strings.Contains(diags[0].Message, "via startPersistentWorkflow") {
		t.Errorf("expected transitive Temporal client diagnostic via startPersistentWorkflow, got: %s", diags[0].Message)
	}
}

func TestTemporalClientAccessorsNotFlagged(t *testing.T) {
	internalPkg := fakeTemporalInternalPkg()
	clientPkg := fakeTemporalClientPkg(internalPkg)
	src := `package temporalclient

import "go.temporal.io/sdk/client"

type Module struct{}

func NewModule(c client.Client) *Module {
	c.ScheduleClient()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"go.temporal.io/sdk/client":   clientPkg,
		"go.temporal.io/sdk/internal": internalPkg,
	})
	if len(diags) != 0 {
		t.Fatalf("expected no diagnostics for Temporal accessors, got %d: %v", len(diags), diags)
	}
}

func TestTemporalScheduleClientLeafMethods(t *testing.T) {
	internalPkg := fakeTemporalInternalPkg()
	clientPkg := fakeTemporalClientPkg(internalPkg)

	for _, methodName := range temporalScheduleClientLeafTestMethods {
		t.Run(methodName, func(t *testing.T) {
			src := `package schedclient

import "go.temporal.io/sdk/client"

type Module struct{}

func NewModule(c client.Client) *Module {
	sc := c.ScheduleClient()
	sc.` + methodName + `()
	return &Module{}
}
`
			diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
				"go.temporal.io/sdk/client":   clientPkg,
				"go.temporal.io/sdk/internal": internalPkg,
			})
			if len(diags) != 1 {
				t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
			}
			if !strings.Contains(diags[0].Message, "Temporal schedule client") {
				t.Errorf("expected diagnostic about Temporal schedule client, got: %s", diags[0].Message)
			}
		})
	}
}

func TestTemporalScheduleHandleLeafMethods(t *testing.T) {
	internalPkg := fakeTemporalInternalPkg()
	clientPkg := fakeTemporalClientPkg(internalPkg)

	for _, methodName := range temporalScheduleHandleLeafTestMethods {
		t.Run(methodName, func(t *testing.T) {
			src := `package schedhandle

import "go.temporal.io/sdk/client"

type Module struct{}

func NewModule(c client.Client) *Module {
	handle := c.ScheduleClient().GetHandle()
	handle.` + methodName + `()
	return &Module{}
}
`
			diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
				"go.temporal.io/sdk/client":   clientPkg,
				"go.temporal.io/sdk/internal": internalPkg,
			})
			if len(diags) != 1 {
				t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
			}
			if !strings.Contains(diags[0].Message, "Temporal schedule handle") {
				t.Errorf("expected diagnostic about Temporal schedule handle, got: %s", diags[0].Message)
			}
		})
	}
}

func TestTemporalScheduleAccessorsNotFlagged(t *testing.T) {
	internalPkg := fakeTemporalInternalPkg()
	clientPkg := fakeTemporalClientPkg(internalPkg)
	src := `package schedaccessors

import "go.temporal.io/sdk/client"

type Module struct{}

func NewModule(c client.Client) *Module {
	handle := c.ScheduleClient().GetHandle()
	handle.GetID()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"go.temporal.io/sdk/client":   clientPkg,
		"go.temporal.io/sdk/internal": internalPkg,
	})
	if len(diags) != 0 {
		t.Fatalf("expected no diagnostics for schedule accessors, got %d: %v", len(diags), diags)
	}
}

func TestTemporalScheduleHelperPropagates(t *testing.T) {
	internalPkg := fakeTemporalInternalPkg()
	clientPkg := fakeTemporalClientPkg(internalPkg)
	src := `package schedhelper

import "go.temporal.io/sdk/client"

type Module struct{}

func getSchedule(c client.Client) {
	handle := c.ScheduleClient().GetHandle()
	handle.Describe()
}

func NewModule(c client.Client) *Module {
	getSchedule(c)
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"go.temporal.io/sdk/client":   clientPkg,
		"go.temporal.io/sdk/internal": internalPkg,
	})
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "Temporal schedule handle") || !strings.Contains(diags[0].Message, "via getSchedule") {
		t.Errorf("expected transitive Temporal schedule diagnostic via getSchedule, got: %s", diags[0].Message)
	}
}

func TestRegisterAndStartRateLimiterNameNotSpecialCased(t *testing.T) {
	src := `package ratelimitername

type Module struct{}

func registerAndStartRateLimiter() {}

func NewModule() *Module {
	registerAndStartRateLimiter()
	return &Module{}
}
`
	diags := runAnalyzer(t, src)
	if len(diags) != 0 {
		t.Fatalf("expected no diagnostics for helper name without leaf side effect, got %d: %v", len(diags), diags)
	}
}

func TestNonTemporalGenericMethod(t *testing.T) {
	src := `package nontemporalcreate

type Module struct{}
type Store interface{ Create(string) }

func NewModule(s Store) *Module {
	s.Create("item")
	return &Module{}
}
`
	diags := runAnalyzer(t, src)
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics for non-Temporal Create, got %d: %v", len(diags), diags)
	}
}

func TestTransitiveHandleFunc(t *testing.T) {
	routerPkg := fakeRouterPkg()
	src := `package transitive

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"

type Module struct{}

func (m *Module) registerRoutes(mux router.ServeMux) {
	mux.HandleFunc("/api", func() {})
}

func NewModule(mux router.ServeMux) *Module {
	m := &Module{}
	m.registerRoutes(mux)
	return m
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router": routerPkg,
	})
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "HTTP routes") {
		t.Errorf("expected diagnostic about HTTP routes, got: %s", diags[0].Message)
	}
	if !strings.Contains(diags[0].Message, "via registerRoutes") {
		t.Errorf("expected '(via registerRoutes)' in message, got: %s", diags[0].Message)
	}
}

func TestTwoLevelTransitive(t *testing.T) {
	routerPkg := fakeRouterPkg()
	src := `package twolevel

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"

type Module struct{}

func (m *Module) registerRoutes(mux router.ServeMux) {
	mux.HandleFunc("/api", func() {})
}

func (m *Module) registerUI(mux router.ServeMux) {
	m.registerRoutes(mux)
}

func NewModule(mux router.ServeMux) *Module {
	m := &Module{}
	m.registerUI(mux)
	return m
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router": routerPkg,
	})
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "HTTP routes") {
		t.Errorf("expected diagnostic about HTTP routes, got: %s", diags[0].Message)
	}
	if !strings.Contains(diags[0].Message, "via registerUI -> registerRoutes") {
		t.Errorf("expected '(via registerUI -> registerRoutes)' in message, got: %s", diags[0].Message)
	}
}

func TestTransitiveGoroutine(t *testing.T) {
	src := `package transgoroutine

type Module struct{}

func (m *Module) startBackground() {
	go func() {}()
}

func NewModule() *Module {
	m := &Module{}
	m.startBackground()
	return m
}
`
	diags := runAnalyzer(t, src)
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "goroutine") {
		t.Errorf("expected diagnostic about goroutines, got: %s", diags[0].Message)
	}
	if !strings.Contains(diags[0].Message, "via startBackground") {
		t.Errorf("expected '(via startBackground)' in message, got: %s", diags[0].Message)
	}
}

func TestGoroutineWithNamedCall(t *testing.T) {
	scriptrtPkg := fakeScriptrtPkg()
	src := `package gonamed

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"

type Module struct{}

func doWork() {
	scriptrt.RegisterFileSource("x")
}

func NewModule() *Module {
	go doWork()
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt": scriptrtPkg,
	})
	if len(diags) != 2 {
		t.Fatalf("expected 2 diagnostics (goroutine + transitive RegisterFileSource), got %d: %v", len(diags), diags)
	}
	var hasGoroutine, hasRegister bool
	for _, d := range diags {
		if strings.Contains(d.Message, "goroutine") {
			hasGoroutine = true
		}
		if strings.Contains(d.Message, "RegisterFileSource") {
			hasRegister = true
		}
	}
	if !hasGoroutine {
		t.Error("expected goroutine diagnostic")
	}
	if !hasRegister {
		t.Errorf("expected transitive RegisterFileSource diagnostic via doWork, got: %v", diags)
	}
}

func TestInitFunction(t *testing.T) {
	scriptrtPkg := fakeScriptrtPkg()
	src := `package initfn

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"

func init() {
	scriptrt.RegisterFileSource("x")
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt": scriptrtPkg,
	})
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "RegisterFileSource") {
		t.Errorf("expected RegisterFileSource diagnostic, got: %s", diags[0].Message)
	}
}

func TestPackageLevelVarInitializer(t *testing.T) {
	scriptrtPkg := fakeScriptrtPkg()
	// Use a func literal wrapper since RegisterFileSource has no return value.
	src := `package varinit

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"

var _ = func() int { scriptrt.RegisterFileSource("x"); return 0 }()
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt": scriptrtPkg,
	})
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "RegisterFileSource") {
		t.Errorf("expected RegisterFileSource diagnostic, got: %s", diags[0].Message)
	}
}

func TestPackageLevelVarReceiverRule(t *testing.T) {
	src := `package varreceiver

import "net/http"

var _ = func() int {
	var client *http.Client
	client.Do()
	return 0
}()
`
	diags := runAnalyzerWithImports(t, src, fakeHTTPImports())
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "external HTTP service") {
		t.Errorf("expected diagnostic about external HTTP service calls, got: %s", diags[0].Message)
	}
}

func TestPackageLevelVarCrossPackageFact(t *testing.T) {
	crossPkg, importedFacts := fakeSideEffectPkgWithFact()
	// Use a func literal wrapper since Configure has no return value.
	src := `package varcross

import "example.com/sideeffect"

var _ = func() int { sideeffect.Configure(); return 0 }()
`
	diags, _ := runAnalyzerWithFacts(t, src, map[string]*types.Package{
		"example.com/sideeffect": crossPkg,
	}, importedFacts)
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "Temporal client") {
		t.Errorf("expected Temporal client diagnostic, got: %s", diags[0].Message)
	}
}

func TestPackageLevelVarSamePackageTransitive(t *testing.T) {
	src := `package vartrans

type Module struct{}

func setup() {
	go func() {}()
}

var _ = func() int { setup(); return 0 }()
`
	diags := runAnalyzer(t, src)
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "goroutine") {
		t.Errorf("expected diagnostic about goroutines, got: %s", diags[0].Message)
	}
	if !strings.Contains(diags[0].Message, "via setup") {
		t.Errorf("expected '(via setup)' in message, got: %s", diags[0].Message)
	}
}

func TestPackageLevelVarGoroutine(t *testing.T) {
	src := `package vargoroutine

var _ = func() int { go func() {}(); return 0 }()
`
	diags := runAnalyzer(t, src)
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "goroutine") {
		t.Errorf("expected diagnostic about goroutines, got: %s", diags[0].Message)
	}
}

func TestMixedDirectAndTransitive(t *testing.T) {
	routerPkg := fakeRouterPkg()
	src := `package mixed

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"

type Module struct{}

func (m *Module) registerRoutes(mux router.ServeMux) {
	mux.HandleFunc("/api", func() {})
}

func NewModule(mux router.ServeMux) *Module {
	mux.HandleFunc("/health", func() {})
	m := &Module{}
	m.registerRoutes(mux)
	return m
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router": routerPkg,
	})
	if len(diags) != 2 {
		t.Fatalf("expected 2 diagnostics, got %d: %v", len(diags), diags)
	}
}

func TestTransitiveClean(t *testing.T) {
	src := `package transclean

type Module struct{ name string }

func (m *Module) setName(name string) {
	m.name = name
}

func NewModule(name string) *Module {
	m := &Module{}
	m.setName(name)
	return m
}
`
	diags := runAnalyzer(t, src)
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics, got %d: %v", len(diags), diags)
	}
}

func TestRecursiveSafety(t *testing.T) {
	src := `package recursive

type Module struct{}

func (m *Module) a() { m.b() }
func (m *Module) b() { m.a() }

func NewModule() *Module {
	m := &Module{}
	m.a()
	return m
}
`
	diags := runAnalyzer(t, src)
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics for recursive calls without violations, got %d: %v", len(diags), diags)
	}
}

func TestRecursiveCyclePropagatesViolation(t *testing.T) {
	routerPkg := fakeRouterPkg()
	src := `package recursiveviolation

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"

type Module struct{}

func (m *Module) a(mux router.ServeMux) { m.b(mux) }
func (m *Module) b(mux router.ServeMux) {
	m.a(mux)
	mux.HandleFunc("/api", func() {})
}

func NewModule(mux router.ServeMux) *Module {
	m := &Module{}
	m.a(mux)
	return m
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router": routerPkg,
	})
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "HTTP routes") {
		t.Errorf("expected diagnostic about HTTP routes, got: %s", diags[0].Message)
	}
	if !strings.Contains(diags[0].Message, "via a -> b") {
		t.Errorf("expected '(via a -> b)' in message, got: %s", diags[0].Message)
	}
}

func TestPackageLevelVarCyclePropagatesViolation(t *testing.T) {
	src := `package varcycle

func a() { b() }
func b() {
	a()
	go func() {}()
}

var _ = func() int { a(); return 0 }()
`
	diags := runAnalyzer(t, src)
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "goroutine") {
		t.Errorf("expected diagnostic about goroutines, got: %s", diags[0].Message)
	}
	if !strings.Contains(diags[0].Message, "via a -> b") {
		t.Errorf("expected '(via a -> b)' in message, got: %s", diags[0].Message)
	}
}

// fakeSideEffectPkgWithFact builds a fake package with a pre-populated SideEffectFact
// simulating upstream analysis.
func fakeSideEffectPkgWithFact() (*types.Package, map[types.Object]*constructorcheck.SideEffectFact) {
	pkg := types.NewPackage("example.com/sideeffect", "sideeffect")
	configure := types.NewFunc(token.NoPos, pkg, "Configure", types.NewSignatureType(
		nil, nil, nil, nil, nil, false,
	))
	pkg.Scope().Insert(configure)
	pkg.MarkComplete()
	facts := map[types.Object]*constructorcheck.SideEffectFact{
		configure: {Message: "must not use Temporal client in module constructor"},
	}
	return pkg, facts
}

func TestCrossPackageFactImport(t *testing.T) {
	crossPkg, importedFacts := fakeSideEffectPkgWithFact()

	src := `package crossfact

import "example.com/sideeffect"

type Module struct{}

func NewModule() *Module {
	sideeffect.Configure()
	return &Module{}
}
`
	diags, _ := runAnalyzerWithFacts(t, src, map[string]*types.Package{
		"example.com/sideeffect": crossPkg,
	}, importedFacts)
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "Temporal client") {
		t.Errorf("expected diagnostic about Temporal client, got: %s", diags[0].Message)
	}
}

func TestTransitiveCrossPackage(t *testing.T) {
	crossPkg, importedFacts := fakeSideEffectPkgWithFact()

	src := `package transcross

import "example.com/sideeffect"

type Module struct{}

func (m *Module) setupExternal() {
	sideeffect.Configure()
}

func NewModule() *Module {
	m := &Module{}
	m.setupExternal()
	return m
}
`
	diags, _ := runAnalyzerWithFacts(t, src, map[string]*types.Package{
		"example.com/sideeffect": crossPkg,
	}, importedFacts)
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Message, "Temporal client") {
		t.Errorf("expected diagnostic about Temporal client, got: %s", diags[0].Message)
	}
	if !strings.Contains(diags[0].Message, "via setupExternal") {
		t.Errorf("expected '(via setupExternal)' in message, got: %s", diags[0].Message)
	}
}

func TestFactExport(t *testing.T) {
	// A non-constructor function with a violation should export a SideEffectFact.
	routerPkg := fakeRouterPkg()
	src := `package factexport

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"

type Module struct{}

func (m *Module) registerRoutes(mux router.ServeMux) {
	mux.HandleFunc("/api", func() {})
}
`
	_, exported := runAnalyzerWithFacts(t, src, map[string]*types.Package{
		"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router": routerPkg,
	}, nil)
	if len(exported) != 1 {
		t.Fatalf("expected 1 exported fact, got %d", len(exported))
	}
	for _, f := range exported {
		if !strings.Contains(f.Message, "HTTP routes") {
			t.Errorf("expected fact about HTTP routes, got: %s", f.Message)
		}
	}
}

func TestCleanFunctionNoFact(t *testing.T) {
	src := `package cleanfact

type Module struct{}

func (m *Module) setName(name string) {}
`
	_, exported := runAnalyzerWithFacts(t, src, nil, nil)
	if len(exported) != 0 {
		t.Errorf("expected no exported facts for clean function, got %d", len(exported))
	}
}

func TestIgnoreDirective(t *testing.T) {
	src := `package ignoredir

type Module struct{}

func NewModule() *Module {
	//constructorcheck:ignore
	go func() {}()
	return &Module{}
}
`
	diags := runAnalyzer(t, src)
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics with ignore directive, got %d: %v", len(diags), diags)
	}
}

func TestIgnoreDirectiveOnFunctionDoesNotSuppressConstructor(t *testing.T) {
	src := `package ignoredirfunc

type Module struct{}

//constructorcheck:ignore
func NewModule() *Module {
	go func() {}()
	return &Module{}
}
`
	diags := runAnalyzer(t, src)
	if len(diags) != 1 {
		t.Fatalf("expected function-level ignore not to suppress constructor diagnostics, got %d: %v", len(diags), diags)
	}
}

func TestIgnoreDirectiveDoesNotExportFacts(t *testing.T) {
	routerPkg := fakeRouterPkg()
	src := `package ignorefact

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"

type Module struct{}

func NewModule(mux router.ServeMux) *Module {
	//constructorcheck:ignore
	mux.HandleFunc("/api", func() {})
	return &Module{}
}
`
	diags, exported := runAnalyzerWithFacts(t, src, map[string]*types.Package{
		"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router": routerPkg,
	}, nil)
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics with ignore directive, got %d: %v", len(diags), diags)
	}
	if len(exported) != 0 {
		t.Fatalf("expected no exported facts with ignore directive, got %d", len(exported))
	}
}

func TestIgnoreDirectiveOnHelperStopsPropagation(t *testing.T) {
	src := `package ignorehelper

type Module struct{}

func registerLegacyHook() {
	//constructorcheck:ignore
	go func() {}()
}

func NewModule() *Module {
	registerLegacyHook()
	return &Module{}
}
`
	diags := runAnalyzer(t, src)
	if len(diags) != 0 {
		t.Errorf("expected ignored helper not to propagate diagnostics, got %d: %v", len(diags), diags)
	}
}

func TestIgnoreVarInitializer(t *testing.T) {
	scriptrtPkg := fakeScriptrtPkg()
	src := `package ignorevar

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"

//constructorcheck:ignore
var _ = func() int { scriptrt.RegisterFileSource("x"); return 0 }()
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt": scriptrtPkg,
	})
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics with ignore directive on var, got %d: %v", len(diags), diags)
	}
}

func TestIgnoreDirectiveInsideVarInitializer(t *testing.T) {
	scriptrtPkg := fakeScriptrtPkg()
	src := `package ignorevarstmt

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"

var _ = func() int {
	//constructorcheck:ignore
	scriptrt.RegisterFileSource("x")
	return 0
}()
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt": scriptrtPkg,
	})
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics with ignore directive inside var initializer, got %d: %v", len(diags), diags)
	}
}

func TestClosureArgumentNotFlagged(t *testing.T) {
	scriptrtPkg := fakeScriptrtPkg()
	src := `package closurearg

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"

type Module struct{}
type Registry interface{ Register(string, interface{}) }

func NewModule(r Registry) *Module {
	r.Register("callback", func() {
		scriptrt.RegisterFileSource("runs-later")
	})
	return &Module{}
}
`
	diags := runAnalyzerWithImports(t, src, map[string]*types.Package{
		"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt": scriptrtPkg,
	})
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics for closure argument (runs later, not at construction), got %d: %v", len(diags), diags)
	}
}

func TestClosureInVarTableNotFlagged(t *testing.T) {
	src := `package vartable

type testCase struct {
	run func()
}

var tests = []testCase{
	{
		run: func() {
			go func() {}()
		},
	},
}
`
	diags := runAnalyzer(t, src)
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics for closure stored in var initializer table, got %d: %v", len(diags), diags)
	}
}

// checkFakePkg type-checks src as the package at path, so a test can import a
// stand-in that uses generics without building its types by hand.
func checkFakePkg(t *testing.T, path, src string) *types.Package {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "fake.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := (&types.Config{Importer: importer.Default()}).Check(path, fset, []*ast.File{f}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return pkg
}

const fakeModulesPath = "github.com/dsx-ai-factory/remediation-orchestrator/modules"

// fakeModulesPkg stands in for package modules: RegisterConstruct and
// RegisterFamily with their real type constraints, LoadDependency, and Other,
// which takes a callback but registers nothing.
func fakeModulesPkg(t *testing.T) map[string]*types.Package {
	t.Helper()
	return map[string]*types.Package{fakeModulesPath: checkFakePkg(t, fakeModulesPath, `package modules

type ModuleConfig interface{ Validate() error }
type Module interface{}
type Loader struct{}
type Infra struct{}

func RegisterConstruct[T any, PT interface {
	*T
	ModuleConfig
}](name string, construct func(cfg PT, l *Loader, infra Infra) (Module, error)) {
}

func RegisterFamily[T any, PT interface {
	*T
	ModuleConfig
}](prefix string, construct func(cfg PT, name string, l *Loader, infra Infra) (Module, error)) {
}

func LoadDependency[M Module](l *Loader, name string) (M, error) {
	var zero M
	return zero, nil
}

func Other(f func()) {}
`)}
}

func withImports(sets ...map[string]*types.Package) map[string]*types.Package {
	merged := map[string]*types.Package{}
	for _, set := range sets {
		for path, pkg := range set {
			merged[path] = pkg
		}
	}
	return merged
}

// registeredModuleHeader declares a config type the fake RegisterConstruct
// accepts. Each source appends its own imports and registration.
const registeredModuleHeader = `
type Config struct{}

func (*Config) Validate() error { return nil }
`

func diagnosticsContaining(diags []analysis.Diagnostic, substr string) int {
	n := 0
	for _, d := range diags {
		if strings.Contains(d.Message, substr) {
			n++
		}
	}
	return n
}

func TestRegisteredConstructorLiteral(t *testing.T) {
	for name, src := range map[string]string{
		"literal in init": `package reg
import "github.com/dsx-ai-factory/remediation-orchestrator/modules"
` + registeredModuleHeader + `
func init() {
	modules.RegisterConstruct("x", func(cfg *Config, l *modules.Loader, infra modules.Infra) (modules.Module, error) {
		go func() {}()
		return nil, nil
	})
}
`,
		"explicit type arguments": `package reg
import "github.com/dsx-ai-factory/remediation-orchestrator/modules"
` + registeredModuleHeader + `
func init() {
	modules.RegisterConstruct[Config]("x", func(cfg *Config, l *modules.Loader, infra modules.Infra) (modules.Module, error) {
		go func() {}()
		return nil, nil
	})
}
`,
		"import alias": `package reg
import m "github.com/dsx-ai-factory/remediation-orchestrator/modules"
` + registeredModuleHeader + `
func init() {
	m.RegisterConstruct("x", func(cfg *Config, l *m.Loader, infra m.Infra) (m.Module, error) {
		go func() {}()
		return nil, nil
	})
}
`,
		"registration in a helper": `package reg
import "github.com/dsx-ai-factory/remediation-orchestrator/modules"
` + registeredModuleHeader + `
func register() {
	modules.RegisterConstruct("x", func(cfg *Config, l *modules.Loader, infra modules.Infra) (modules.Module, error) {
		go func() {}()
		return nil, nil
	})
}
`,
		"family literal": `package reg
import "github.com/dsx-ai-factory/remediation-orchestrator/modules"
` + registeredModuleHeader + `
func init() {
	modules.RegisterFamily("x_", func(cfg *Config, name string, l *modules.Loader, infra modules.Infra) (modules.Module, error) {
		go func() {}()
		return nil, nil
	})
}
`,
		"registration in a var initializer": `package reg
import "github.com/dsx-ai-factory/remediation-orchestrator/modules"
` + registeredModuleHeader + `
var _ = func() bool {
	modules.RegisterConstruct("x", func(cfg *Config, l *modules.Loader, infra modules.Infra) (modules.Module, error) {
		go func() {}()
		return nil, nil
	})
	return true
}()
`,
	} {
		t.Run(name, func(t *testing.T) {
			diags := runAnalyzerWithImports(t, src, fakeModulesPkg(t))
			if len(diags) != 1 || diagnosticsContaining(diags, "goroutine") != 1 || diagnosticsContaining(diags, "via") != 0 {
				t.Fatalf("expected one goroutine diagnostic at the literal, got %d: %v", len(diags), diags)
			}
		})
	}
}

func TestRegisteredConstructorLiteralReachesHelpersAndFacts(t *testing.T) {
	sideEffectPkg, facts := fakeSideEffectPkgWithFact()
	for name, tc := range map[string]struct {
		src     string
		imports map[string]*types.Package
		want    string
	}{
		"same-package helper": {
			src: `package reg
import (
	"context"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)
` + registeredModuleHeader + `
func setup() { _ = context.Background() }

func init() {
	modules.RegisterConstruct("x", func(cfg *Config, l *modules.Loader, infra modules.Infra) (modules.Module, error) {
		setup()
		return nil, nil
	})
}
`,
			imports: withImports(fakeModulesPkg(t), fakeContextImports()),
			want:    "(via setup)",
		},
		"cross-package fact": {
			src: `package reg
import (
	"example.com/sideeffect"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)
` + registeredModuleHeader + `
func init() {
	modules.RegisterConstruct("x", func(cfg *Config, l *modules.Loader, infra modules.Infra) (modules.Module, error) {
		sideeffect.Configure()
		return nil, nil
	})
}
`,
			imports: withImports(fakeModulesPkg(t), map[string]*types.Package{"example.com/sideeffect": sideEffectPkg}),
			want:    "Temporal client",
		},
		"receiver rule": {
			src: `package reg
import (
	"net/http"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)
` + registeredModuleHeader + `
var client *http.Client

func init() {
	modules.RegisterConstruct("x", func(cfg *Config, l *modules.Loader, infra modules.Infra) (modules.Module, error) {
		client.Do()
		return nil, nil
	})
}
`,
			imports: withImports(fakeModulesPkg(t), fakeHTTPImports()),
			want:    "external HTTP service",
		},
	} {
		t.Run(name, func(t *testing.T) {
			diags, _ := runAnalyzerWithFacts(t, tc.src, tc.imports, facts)
			if len(diags) != 1 || diagnosticsContaining(diags, tc.want) != 1 {
				t.Fatalf("expected one diagnostic containing %q, got %d: %v", tc.want, len(diags), diags)
			}
		})
	}
}

func TestRegisteredConstructorLiteralClosures(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want int
	}{
		"callback closure runs later":      {body: "callback := func() { go func() {}() }\n\t\t_ = callback", want: 0},
		"immediately invoked closure runs": {body: "func() { go func() {}() }()", want: 1},
	} {
		t.Run(name, func(t *testing.T) {
			src := `package reg
import "github.com/dsx-ai-factory/remediation-orchestrator/modules"
` + registeredModuleHeader + `
func init() {
	modules.RegisterConstruct("x", func(cfg *Config, l *modules.Loader, infra modules.Infra) (modules.Module, error) {
		` + tc.body + `
		return nil, nil
	})
}
`
			if diags := runAnalyzerWithImports(t, src, fakeModulesPkg(t)); len(diags) != tc.want {
				t.Fatalf("expected %d diagnostics, got %d: %v", tc.want, len(diags), diags)
			}
		})
	}
}

// Constructor shapes that registered modules use, written here so the test
// does not depend on module code.
func TestRegisteredConstructorShapesPass(t *testing.T) {
	for name, src := range map[string]string{
		"literal calling a clean NewModule": `package reg
import "github.com/dsx-ai-factory/remediation-orchestrator/modules"
` + registeredModuleHeader + `
type Module struct{}

func NewModule() *Module { return &Module{} }

func init() {
	modules.RegisterConstruct("x", func(cfg *Config, l *modules.Loader, infra modules.Infra) (modules.Module, error) {
		return NewModule(), nil
	})
}
`,
		"literal loading dependencies": `package reg
import "github.com/dsx-ai-factory/remediation-orchestrator/modules"
` + registeredModuleHeader + `
type Module struct{}
type Dep struct{}

func NewModule(a, b *Dep) *Module { return &Module{} }

func init() {
	modules.RegisterConstruct("x", func(cfg *Config, l *modules.Loader, infra modules.Infra) (modules.Module, error) {
		a, err := modules.LoadDependency[*Dep](l, "a")
		if err != nil {
			return nil, err
		}
		b, err := modules.LoadDependency[*Dep](l, "b")
		if err != nil {
			return nil, err
		}
		return NewModule(a, b), nil
	})
}
`,
		"literal calling a NewModule with an ignored effect": `package reg
import (
	"context"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)
` + registeredModuleHeader + `
type Module struct{ ctx context.Context }

func NewModule() *Module {
	m := &Module{}
	//constructorcheck:ignore
	m.ctx = context.Background()
	return m
}

func init() {
	modules.RegisterConstruct("x", func(cfg *Config, l *modules.Loader, infra modules.Infra) (modules.Module, error) {
		return NewModule(), nil
	})
}
`,
	} {
		t.Run(name, func(t *testing.T) {
			diags := runAnalyzerWithImports(t, src, withImports(fakeModulesPkg(t), fakeContextImports()))
			if len(diags) != 0 {
				t.Fatalf("expected no diagnostics, got %d: %v", len(diags), diags)
			}
		})
	}
}

func TestRegisteredNamedConstructor(t *testing.T) {
	src := `package reg
import "github.com/dsx-ai-factory/remediation-orchestrator/modules"
` + registeredModuleHeader + `
func construct(cfg *Config, l *modules.Loader, infra modules.Infra) (modules.Module, error) {
	go func() {}()
	return nil, nil
}

func init() {
	modules.RegisterConstruct("x", construct)
}
`
	diags, facts := runAnalyzerWithFacts(t, src, fakeModulesPkg(t), nil)
	if len(diags) != 1 || diagnosticsContaining(diags, "goroutine") != 1 || diagnosticsContaining(diags, "via") != 0 {
		t.Fatalf("expected one goroutine diagnostic at construct, got %d: %v", len(diags), diags)
	}
	if len(facts) != 1 {
		t.Fatalf("expected construct to keep exporting its fact, got %d facts", len(facts))
	}
	for obj := range facts {
		if obj.Name() != "construct" {
			t.Fatalf("expected the fact on construct, got it on %s", obj.Name())
		}
	}
}

func TestOpaqueRegisteredConstructor(t *testing.T) {
	for name, decl := range map[string]string{
		"package var": `
var construct = func(cfg *Config, l *modules.Loader, infra modules.Infra) (modules.Module, error) { return nil, nil }

func init() { modules.RegisterConstruct("x", construct) }
`,
		"factory result": `
func newConstructor() func(cfg *Config, l *modules.Loader, infra modules.Infra) (modules.Module, error) {
	return nil
}

func init() { modules.RegisterConstruct("x", newConstructor()) }
`,
		"function without a body": `
func construct(cfg *Config, l *modules.Loader, infra modules.Infra) (modules.Module, error)

func init() { modules.RegisterConstruct("x", construct) }
`,
	} {
		t.Run(name, func(t *testing.T) {
			src := `package reg
import "github.com/dsx-ai-factory/remediation-orchestrator/modules"
` + registeredModuleHeader + decl
			diags := runAnalyzerWithImports(t, src, fakeModulesPkg(t))
			if len(diags) != 1 || diagnosticsContaining(diags, "must be a function literal or a function declared in this package") != 1 {
				t.Fatalf("expected one opaque-constructor diagnostic, got %d: %v", len(diags), diags)
			}
		})
	}
}

// The literal is its own unit: init stays clean and exports no fact.
func TestRegisteredConstructorLiteralExportsNoFact(t *testing.T) {
	src := `package reg
import "github.com/dsx-ai-factory/remediation-orchestrator/modules"
` + registeredModuleHeader + `
func init() {
	modules.RegisterConstruct("x", func(cfg *Config, l *modules.Loader, infra modules.Infra) (modules.Module, error) {
		go func() {}()
		return nil, nil
	})
}
`
	diags, facts := runAnalyzerWithFacts(t, src, fakeModulesPkg(t), nil)
	if len(diags) != 1 {
		t.Fatalf("expected one diagnostic, got %d: %v", len(diags), diags)
	}
	if len(facts) != 0 {
		t.Fatalf("expected no exported facts, got %d", len(facts))
	}
}

func TestIgnoreDirectiveInRegisteredConstructor(t *testing.T) {
	for name, tc := range map[string]struct {
		src  string
		want int
	}{
		"ignore inside the literal": {src: `
func init() {
	modules.RegisterConstruct("x", func(cfg *Config, l *modules.Loader, infra modules.Infra) (modules.Module, error) {
		//constructorcheck:ignore
		go func() {}()
		return nil, nil
	})
}
`, want: 0},
		"ignore on the registration": {src: `
func init() {
	//constructorcheck:ignore
	modules.RegisterConstruct("x", func(cfg *Config, l *modules.Loader, infra modules.Infra) (modules.Module, error) {
		go func() {}()
		return nil, nil
	})
}
`, want: 1},
	} {
		t.Run(name, func(t *testing.T) {
			src := `package reg
import "github.com/dsx-ai-factory/remediation-orchestrator/modules"
` + registeredModuleHeader + tc.src
			if diags := runAnalyzerWithImports(t, src, fakeModulesPkg(t)); len(diags) != tc.want {
				t.Fatalf("expected %d diagnostics, got %d: %v", tc.want, len(diags), diags)
			}
		})
	}
}

func TestNonRegistrationClosuresNotFlagged(t *testing.T) {
	for name, src := range map[string]string{
		"another modules function": `package reg
import "github.com/dsx-ai-factory/remediation-orchestrator/modules"

func init() {
	modules.Other(func() { go func() {}() })
}
`,
		"a local RegisterConstruct": `package reg

func RegisterConstruct(name string, f func()) {}

func init() {
	RegisterConstruct("x", func() { go func() {}() })
}
`,
	} {
		t.Run(name, func(t *testing.T) {
			if diags := runAnalyzerWithImports(t, src, fakeModulesPkg(t)); len(diags) != 0 {
				t.Fatalf("expected no diagnostics, got %d: %v", len(diags), diags)
			}
		})
	}
}

func TestIsRegistrationFunc(t *testing.T) {
	for name, want := range map[string]bool{
		"RegisterConstruct":        true,
		"RegisterFamily":           true,
		"RegisterModuleDescriptor": false,
	} {
		if got := constructorcheck.IsRegistrationFunc(name); got != want {
			t.Errorf("IsRegistrationFunc(%q) = %t, want %t", name, got, want)
		}
	}
}
