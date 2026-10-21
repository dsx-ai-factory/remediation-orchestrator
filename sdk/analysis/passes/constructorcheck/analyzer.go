// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package constructorcheck

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"sort"
	"strings"
	"sync"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/types/typeutil"
)

// SideEffectFact is exported on functions that contain side effects, enabling
// cross-package propagation via the go/analysis fact mechanism.
type SideEffectFact struct {
	Message string
}

func (*SideEffectFact) AFact()           {}
func (f *SideEffectFact) String() string { return f.Message }

// constructorNames are the function names treated as module constructors.
var constructorNames = map[string]bool{
	"NewModule": true,
	"New":       true,
	"init":      true,
}

// modulesPkgPath is the package whose registration functions take a module
// constructor.
const modulesPkgPath = "github.com/dsx-ai-factory/remediation-orchestrator/modules"

// registrationFuncs take a module constructor as an argument. The loader calls
// that constructor after init returns, so without this table the walker would
// read it as an inert callback.
var registrationFuncs = map[string]bool{"RegisterConstruct": true}

// IsRegistrationFunc reports whether name is a modules function that takes a
// module constructor. Tools that find registrations by name read it, so the
// list has one home.
func IsRegistrationFunc(name string) bool { return registrationFuncs[name] }

var Analyzer = &analysis.Analyzer{
	Name:      "constructorcheck",
	Doc:       "reports side effects in module constructors: functions named NewModule, New or init, and functions passed to modules.RegisterConstruct",
	Run:       run,
	FactTypes: []analysis.Fact{&SideEffectFact{}},
}

type receiverRule struct {
	pkgPath  string
	typeName string
	methods  map[string]bool
	message  string
}

type concreteRule struct {
	pkgPath  string
	funcName string
	message  string
}

func methodSet(methods ...string) map[string]bool {
	result := make(map[string]bool, len(methods))
	for _, method := range methods {
		result[method] = true
	}
	return result
}

var pgxDatabaseMethods = methodSet(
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
)

var sqlDatabaseMethods = methodSet(
	"Begin", "BeginTx",
	"Close", "Commit", "Rollback",
	"Conn",
	"Exec", "ExecContext",
	"Ping", "PingContext",
	"Prepare", "PrepareContext",
	"Query", "QueryContext",
	"QueryRow", "QueryRowContext",
	"Raw",
)

var temporalClientMethods = methodSet(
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
)

var temporalScheduleClientMethods = methodSet(
	"Create",
	"List",
)

var temporalScheduleHandleMethods = methodSet(
	"Backfill",
	"Delete",
	"Describe",
	"Pause",
	"Trigger",
	"Unpause",
	"Update",
)

var receiverRules = []receiverRule{
	{pkgPath: "go.temporal.io/sdk/client", typeName: "Client", methods: temporalClientMethods, message: "must not use Temporal client in module constructor"},
	{pkgPath: "go.temporal.io/sdk/internal", typeName: "ScheduleClient", methods: temporalScheduleClientMethods, message: "must not use Temporal schedule client in module constructor"},
	{pkgPath: "go.temporal.io/sdk/internal", typeName: "ScheduleHandle", methods: temporalScheduleHandleMethods, message: "must not use Temporal schedule handle in module constructor"},
	{pkgPath: "github.com/dsx-ai-factory/remediation-orchestrator/sdk/router", typeName: "ServeMux", methods: methodSet("Handle", "HandleFunc"), message: "must not register HTTP routes in module constructor"},
	{pkgPath: "github.com/Azure/azure-sdk-for-go/sdk/azidentity", typeName: "ClientSecretCredential", methods: methodSet("GetToken"), message: "must not fetch Azure token in module constructor"},
	{pkgPath: "github.com/ctreminiom/go-atlassian/v2/jira/internal", typeName: "ServerService", methods: methodSet("Info"), message: "must not call external Jira service in module constructor"},
	{pkgPath: "net/http", typeName: "Client", methods: methodSet("Do"), message: "must not call external HTTP service in module constructor"},
	{pkgPath: "github.com/jackc/pgx/v5/pgxpool", typeName: "Pool", methods: pgxDatabaseMethods, message: "must not access database in module constructor"},
	{pkgPath: "github.com/jackc/pgx/v5/pgxpool", typeName: "Conn", methods: pgxDatabaseMethods, message: "must not access database in module constructor"},
	{pkgPath: "github.com/jackc/pgx/v5", typeName: "Conn", methods: pgxDatabaseMethods, message: "must not access database in module constructor"},
	{pkgPath: "github.com/jackc/pgx/v5", typeName: "Tx", methods: pgxDatabaseMethods, message: "must not access database in module constructor"},
	{pkgPath: "github.com/jackc/pgx/v5/pgconn", typeName: "PgConn", methods: pgxDatabaseMethods, message: "must not access database in module constructor"},
	{pkgPath: "database/sql", typeName: "DB", methods: sqlDatabaseMethods, message: "must not access database in module constructor"},
	{pkgPath: "database/sql", typeName: "Tx", methods: sqlDatabaseMethods, message: "must not access database in module constructor"},
	{pkgPath: "database/sql", typeName: "Conn", methods: sqlDatabaseMethods, message: "must not access database in module constructor"},
	{pkgPath: "database/sql", typeName: "Stmt", methods: sqlDatabaseMethods, message: "must not access database in module constructor"},
}

var concreteRules = []concreteRule{
	{pkgPath: "github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt", funcName: "RegisterFileSource", message: "must not call RegisterFileSource in module constructor"},
	{pkgPath: "context", funcName: "Background", message: "must not create background context in module constructor"},
	{pkgPath: "crypto/tls", funcName: "LoadX509KeyPair", message: "must not load TLS certificate files in module constructor"},
	{pkgPath: "database/sql", funcName: "Open", message: "must not initialize database connection in module constructor"},
	{pkgPath: "database/sql", funcName: "OpenDB", message: "must not initialize database connection in module constructor"},
	{pkgPath: "github.com/jackc/pgx/v5/pgxpool", funcName: "New", message: "must not initialize database connection in module constructor"},
	{pkgPath: "github.com/jackc/pgx/v5/pgxpool", funcName: "NewWithConfig", message: "must not initialize database connection in module constructor"},
	{pkgPath: "github.com/jackc/pgx/v5", funcName: "Connect", message: "must not initialize database connection in module constructor"},
	{pkgPath: "github.com/jackc/pgx/v5", funcName: "ConnectConfig", message: "must not initialize database connection in module constructor"},
	{pkgPath: "github.com/jackc/pgx/v5", funcName: "ConnectWithOptions", message: "must not initialize database connection in module constructor"},
	{pkgPath: "github.com/jackc/pgx/v5/pgconn", funcName: "Connect", message: "must not initialize database connection in module constructor"},
	{pkgPath: "github.com/jackc/pgx/v5/pgconn", funcName: "ConnectConfig", message: "must not initialize database connection in module constructor"},
	{pkgPath: "github.com/jackc/pgx/v5/pgconn", funcName: "ConnectWithOptions", message: "must not initialize database connection in module constructor"},
	{pkgPath: "net/http", funcName: "Get", message: "must not call external HTTP service in module constructor"},
	{pkgPath: "net/http", funcName: "Head", message: "must not call external HTTP service in module constructor"},
	{pkgPath: "net/http", funcName: "Post", message: "must not call external HTTP service in module constructor"},
	{pkgPath: "net/http", funcName: "PostForm", message: "must not call external HTTP service in module constructor"},
	{pkgPath: "os", funcName: "ReadFile", message: "must not read files in module constructor"},
	{pkgPath: "github.com/aws/aws-sdk-go-v2/config", funcName: "LoadDefaultConfig", message: "must not initialize AWS config in module constructor"},
	{pkgPath: "github.com/aws/aws-sdk-go-v2/service/sts", funcName: "NewFromConfig", message: "must not initialize AWS client in module constructor"},
	{pkgPath: "github.com/aws/aws-sdk-go-v2/service/ec2", funcName: "NewFromConfig", message: "must not initialize AWS client in module constructor"},
	{pkgPath: "github.com/aws/aws-sdk-go-v2/service/support", funcName: "NewFromConfig", message: "must not initialize AWS client in module constructor"},
	{pkgPath: "github.com/aws/aws-sdk-go-v2/service/health", funcName: "NewFromConfig", message: "must not initialize AWS client in module constructor"},
	{pkgPath: "github.com/aws/aws-sdk-go-v2/service/autoscaling", funcName: "NewFromConfig", message: "must not initialize AWS client in module constructor"},
	{pkgPath: "github.com/aws/aws-sdk-go-v2/service/s3", funcName: "NewFromConfig", message: "must not initialize AWS client in module constructor"},
	{pkgPath: "cloud.google.com/go/storage", funcName: "NewClient", message: "must not initialize GCS client in module constructor"},
	{pkgPath: "cloud.google.com/go/iam/credentials/apiv1", funcName: "NewIamCredentialsClient", message: "must not initialize GCS IAM client in module constructor"},
	{pkgPath: "cloud.google.com/go/compute/apiv1", funcName: "NewInstancesRESTClient", message: "must not initialize GCP client in module constructor"},
	{pkgPath: "cloud.google.com/go/compute/apiv1", funcName: "NewZoneOperationsRESTClient", message: "must not initialize GCP client in module constructor"},
	{pkgPath: "cloud.google.com/go/compute/apiv1", funcName: "NewReservationsRESTClient", message: "must not initialize GCP client in module constructor"},
	{pkgPath: "cloud.google.com/go/compute/apiv1", funcName: "NewReservationBlocksRESTClient", message: "must not initialize GCP client in module constructor"},
	{pkgPath: "cloud.google.com/go/compute/apiv1", funcName: "NewReservationSubBlocksRESTClient", message: "must not initialize GCP client in module constructor"},
	{pkgPath: "github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian/jira", funcName: "GetAPIVersion", message: "must not detect Jira API version in module constructor"},
	{pkgPath: "github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian/jira", funcName: "CreateClient", message: "must not initialize Jira client in module constructor"},
	{pkgPath: "github.com/dsx-ai-factory/remediation-orchestrator/modules/oci", funcName: "GetOCIConfig", message: "must not initialize OCI config in module constructor"},
	{pkgPath: "github.com/oracle/oci-go-sdk/v65/core", funcName: "NewComputeClientWithConfigurationProvider", message: "must not initialize OCI client in module constructor"},
	{pkgPath: "github.com/oracle/oci-go-sdk/v65/cims", funcName: "NewIncidentClientWithConfigurationProvider", message: "must not initialize OCI client in module constructor"},
	{pkgPath: "github.com/oracle/oci-go-sdk/v65/objectstorage", funcName: "NewObjectStorageClientWithConfigurationProvider", message: "must not initialize OCI client in module constructor"},
}

// modulesPkgSegment scopes the NewClient check to module packages, in this Go
// module or in one that links these modules: a package-level NewClient there
// builds that module's client.
const modulesPkgSegment = "/modules/"

func matchConcreteRule(callee *types.Func) string {
	if callee.Pkg() == nil {
		return ""
	}
	for _, r := range concreteRules {
		if callee.Name() != r.funcName {
			continue
		}
		if callee.Pkg().Path() == r.pkgPath {
			return r.message
		}
	}
	if callee.Name() == "NewClient" && callee.Signature().Recv() == nil && strings.Contains(callee.Pkg().Path(), modulesPkgSegment) {
		return "must not initialize a client in module constructor"
	}
	return ""
}

func matchReceiverRule(t types.Type, methodName string) string {
	obj := extractTypeName(t)
	if obj == nil || obj.Pkg() == nil {
		return ""
	}
	for _, r := range receiverRules {
		if obj.Pkg().Path() == r.pkgPath && obj.Name() == r.typeName && r.methods[methodName] {
			return r.message
		}
	}
	return ""
}

func extractTypeName(t types.Type) *types.TypeName {
	switch typ := t.(type) {
	case *types.Named:
		return typ.Obj()
	case *types.Alias:
		return typ.Obj()
	case *types.Pointer:
		return extractTypeName(typ.Elem())
	default:
		return nil
	}
}

type funcInfo struct {
	fn               *types.Func // nil for a constructor literal passed to a registration function
	directViolations []violation
	samePackageCalls map[*funcInfo]token.Pos // nil until first call
	mu               sync.Mutex
	resolvedResult   []resolvedViolation
}

func (fi *funcInfo) addViolation(v violation) {
	fi.mu.Lock()
	defer fi.mu.Unlock()
	fi.directViolations = append(fi.directViolations, v)
}

func (fi *funcInfo) addSamePackageCall(callee *funcInfo, pos token.Pos) {
	fi.mu.Lock()
	defer fi.mu.Unlock()
	if fi.samePackageCalls == nil {
		fi.samePackageCalls = make(map[*funcInfo]token.Pos)
	}
	if _, ok := fi.samePackageCalls[callee]; !ok {
		fi.samePackageCalls[callee] = pos
	}
}

type violation struct {
	pos     token.Pos
	message string
}

type resolvedViolation struct {
	pos     token.Pos
	leafPos token.Pos
	origin  *types.Func
	message string
	chain   []string
}

type resolvedKey struct {
	pos     token.Pos
	leafPos token.Pos
	origin  *types.Func
	message string
}

type calleeEntry struct {
	info *funcInfo
	pos  token.Pos
}

func buildIgnoreMap(fset *token.FileSet, files []*ast.File) map[ast.Node]struct{} {
	m := make(map[ast.Node]struct{})
	for _, f := range files {
		var comments []*ast.CommentGroup
		for _, group := range f.Comments {
			for _, comment := range group.List {
				if strings.HasPrefix(comment.Text, "//constructorcheck:ignore") {
					comments = append(comments, group)
					break
				}
			}
		}
		if len(comments) == 0 {
			continue
		}
		for k := range ast.NewCommentMap(fset, f, comments) {
			m[k] = struct{}{}
		}
	}
	return m
}

func run(pass *analysis.Pass) (interface{}, error) {
	ignoreMap := buildIgnoreMap(pass.Fset, pass.Files)

	var (
		mapMu   sync.Mutex
		infoMap = make(map[*types.Func]*funcInfo)
	)

	getOrCreate := func(fn *types.Func) *funcInfo {
		mapMu.Lock()
		defer mapMu.Unlock()
		info, ok := infoMap[fn]
		if !ok {
			info = &funcInfo{fn: fn}
			infoMap[fn] = info
		}
		return info
	}

	// Pass 1: Collect function info concurrently per file.
	var wg sync.WaitGroup
	for _, file := range pass.Files {
		wg.Add(1)
		go func(file *ast.File) {
			defer wg.Done()
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if ok && fn.Body != nil {
					collectFuncInfo(pass, fn, getOrCreate, ignoreMap)
				}
			}
		}(file)
	}
	wg.Wait()

	// Registered constructors need the complete infoMap, so they are found
	// after pass 1.
	regs := collectRegistrations(pass, infoMap, getOrCreate, ignoreMap)

	// Pass 2: Resolve all functions, export facts, report on constructors.
	infos := sortedFuncInfos(infoMap)
	resolveAll(slices.Concat(infos, regs.literals))
	for _, info := range infos {
		violations := info.resolvedResult
		if len(violations) > 0 {
			// Export only the first violation as a representative signal for downstream
			// packages. The fact's purpose is binary (has side effects or not), not full
			// diagnostics, so downstream consumers see one message rather than all violations.
			pass.ExportObjectFact(info.fn, &SideEffectFact{Message: violations[0].message})
		}
		if constructorNames[info.fn.Name()] || regs.named[info] {
			reportViolations(pass, violations)
		}
	}
	// A registered literal has no object, so it exports no fact.
	for _, info := range regs.literals {
		reportViolations(pass, info.resolvedResult)
	}
	for _, v := range regs.opaque {
		pass.Reportf(v.pos, "%s", v.message)
	}

	// Pass 3: Check package-level var initializers for side effects.
	checkVarInitializers(pass, infoMap, ignoreMap)

	return nil, nil
}

// collectIIFEs returns the set of function literals that are immediately invoked
// at their defining site (i.e. `func(){...}()`), so the walker can distinguish
// them from inert closures passed as callbacks or stored in data literals.
func collectIIFEs(node ast.Node) map[*ast.FuncLit]struct{} {
	iifes := make(map[*ast.FuncLit]struct{})
	ast.Inspect(node, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if lit, ok := call.Fun.(*ast.FuncLit); ok {
				iifes[lit] = struct{}{}
			}
		}
		return true
	})
	return iifes
}

func checkVarInitializers(pass *analysis.Pass, infoMap map[*types.Func]*funcInfo, ignored map[ast.Node]struct{}) {
	for _, file := range pass.Files {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			if _, skip := ignored[gen]; skip {
				continue
			}
			for _, spec := range gen.Specs {
				vs := spec.(*ast.ValueSpec)
				for _, val := range vs.Values {
					iifes := collectIIFEs(val)
					ast.Inspect(val, func(node ast.Node) bool {
						if node == nil {
							return true
						}
						if _, skip := ignored[node]; skip {
							return false
						}
						if lit, ok := node.(*ast.FuncLit); ok {
							_, isIIFE := iifes[lit]
							return isIIFE
						}
						if _, ok := node.(*ast.GoStmt); ok {
							pass.Reportf(node.Pos(), "must not launch goroutines in module constructor")
							return true
						}
						call, ok := node.(*ast.CallExpr)
						if !ok {
							return true
						}
						handled := false
						if callee, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func); ok {
							if msg := matchConcreteRule(callee); msg != "" {
								pass.Reportf(call.Pos(), "%s", msg)
								handled = true
							} else if msg := matchReceiverCall(pass, call); msg != "" {
								pass.Reportf(call.Pos(), "%s", msg)
								handled = true
							} else if callee.Pkg() == pass.Pkg {
								if info, ok := infoMap[callee]; ok {
									for _, v := range info.resolvedResult {
										chain := make([]string, 0, len(v.chain)+1)
										chain = append(chain, callee.Name())
										chain = append(chain, v.chain...)
										pass.Reportf(call.Pos(), "%s (via %s)", v.message, strings.Join(chain, " -> "))
									}
								}
								handled = true
							} else if callee.Pkg() != nil {
								var fact SideEffectFact
								if pass.ImportObjectFact(callee, &fact) {
									pass.Reportf(call.Pos(), "%s", fact.Message)
									handled = true
								}
							}
						}
						if !handled {
							if msg := matchReceiverCall(pass, call); msg != "" {
								pass.Reportf(call.Pos(), "%s", msg)
							}
						}
						return true
					})
				}
			}
		}
	}
}

func reportViolations(pass *analysis.Pass, violations []resolvedViolation) {
	for _, v := range violations {
		if len(v.chain) == 0 {
			pass.Reportf(v.pos, "%s", v.message)
		} else {
			pass.Reportf(v.pos, "%s (via %s)", v.message, strings.Join(v.chain, " -> "))
		}
	}
}

// registrations are the constructors passed to a registration function.
type registrations struct {
	literals []*funcInfo        // in source order, each with a nil fn
	named    map[*funcInfo]bool // functions declared with a body in this package
	opaque   []violation        // arguments the analyzer cannot see into
}

// collectRegistrations finds every call to a registration function, wherever it
// sits, and returns the constructors passed to it. The search ignores
// //constructorcheck:ignore, so an ignore on the registration statement does not
// hide the constructor. An ignore inside a literal still applies to its node.
func collectRegistrations(pass *analysis.Pass, infoMap map[*types.Func]*funcInfo, getOrCreate func(*types.Func) *funcInfo, ignored map[ast.Node]struct{}) registrations {
	declared := make(map[*types.Func]bool)
	for _, file := range pass.Files {
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
				if obj, ok := pass.TypesInfo.Defs[fn.Name].(*types.Func); ok {
					declared[obj] = true
				}
			}
		}
	}

	regs := registrations{named: make(map[*funcInfo]bool)}
	for _, file := range pass.Files {
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			callee, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
			if !ok || callee.Pkg() == nil || callee.Pkg().Path() != modulesPkgPath || !registrationFuncs[callee.Name()] {
				return true
			}
			for _, arg := range call.Args {
				if _, isFunc := pass.TypesInfo.TypeOf(arg).Underlying().(*types.Signature); !isFunc {
					continue
				}
				switch a := ast.Unparen(arg).(type) {
				case *ast.FuncLit:
					info := &funcInfo{}
					collectBody(pass, info, a.Body, getOrCreate, ignored)
					regs.literals = append(regs.literals, info)
					continue
				case *ast.Ident:
					if fn, ok := pass.TypesInfo.Uses[a].(*types.Func); ok && declared[fn] {
						regs.named[infoMap[fn]] = true
						continue
					}
				}
				regs.opaque = append(regs.opaque, violation{
					pos:     arg.Pos(),
					message: fmt.Sprintf("module constructor passed to %s must be a function literal or a function declared in this package", callee.Name()),
				})
			}
			return true
		})
	}
	return regs
}

func collectFuncInfo(pass *analysis.Pass, fn *ast.FuncDecl, getOrCreate func(*types.Func) *funcInfo, ignored map[ast.Node]struct{}) {
	obj, ok := pass.TypesInfo.Defs[fn.Name].(*types.Func)
	if !ok {
		return
	}
	collectBody(pass, getOrCreate(obj), fn.Body, getOrCreate, ignored)
}

// collectBody records the violations and same-package calls in body as info's.
func collectBody(pass *analysis.Pass, info *funcInfo, body *ast.BlockStmt, getOrCreate func(*types.Func) *funcInfo, ignored map[ast.Node]struct{}) {
	iifes := collectIIFEs(body)
	ast.Inspect(body, func(node ast.Node) bool {
		if node == nil {
			return true
		}
		if _, skip := ignored[node]; skip {
			return false
		}
		if lit, ok := node.(*ast.FuncLit); ok {
			_, isIIFE := iifes[lit]
			return isIIFE
		}
		switch stmt := node.(type) {
		case *ast.GoStmt:
			info.addViolation(violation{
				pos:     stmt.Pos(),
				message: "must not launch goroutines in module constructor",
			})
			// Continue descent so the GoStmt's inner CallExpr is also visited,
			// recording any call edges and receiver/concrete rule violations.
			return true
		case *ast.CallExpr:
			handled := false
			if callee, ok := typeutil.Callee(pass.TypesInfo, stmt).(*types.Func); ok {
				if msg := matchConcreteRule(callee); msg != "" {
					info.addViolation(violation{pos: stmt.Pos(), message: msg})
					handled = true
				} else if msg := matchReceiverCall(pass, stmt); msg != "" {
					info.addViolation(violation{pos: stmt.Pos(), message: msg})
					handled = true
				} else if callee.Pkg() == pass.Pkg {
					calleeInfo := getOrCreate(callee)
					info.addSamePackageCall(calleeInfo, stmt.Pos())
					handled = true
				} else if callee.Pkg() != nil && callee.Pkg() != pass.Pkg {
					var fact SideEffectFact
					if pass.ImportObjectFact(callee, &fact) {
						info.addViolation(violation{pos: stmt.Pos(), message: fact.Message})
						handled = true
					}
				}
			}
			if !handled {
				if sel, ok := stmt.Fun.(*ast.SelectorExpr); ok {
					if recvType := pass.TypesInfo.TypeOf(sel.X); recvType != nil {
						if msg := matchReceiverRule(recvType, sel.Sel.Name); msg != "" {
							info.addViolation(violation{pos: stmt.Pos(), message: msg})
						}
					}
				}
			}
		}
		return true
	})
}

func matchReceiverCall(pass *analysis.Pass, call *ast.CallExpr) string {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	recvType := pass.TypesInfo.TypeOf(sel.X)
	if recvType == nil {
		return ""
	}
	return matchReceiverRule(recvType, sel.Sel.Name)
}

// resolveAll computes reachable same-package side effects by seeding each
// function with direct violations, then propagating callee results until stable.
// A registered literal is never a callee, so it only pulls from its callees.
func resolveAll(infos []*funcInfo) {
	seen := make(map[*funcInfo]map[resolvedKey]bool, len(infos))

	for _, info := range infos {
		for _, v := range info.directViolations {
			addResolved(seen, info, resolvedViolation{
				pos:     v.pos,
				leafPos: v.pos,
				origin:  info.fn,
				message: v.message,
			})
		}
	}

	for changed := true; changed; {
		changed = false
		for _, info := range infos {
			for _, entry := range sortedCallees(info.samePackageCalls) {
				for _, cv := range entry.info.resolvedResult {
					if cv.origin == info.fn {
						continue
					}
					chain := make([]string, 0, len(cv.chain)+1)
					chain = append(chain, entry.info.fn.Name())
					chain = append(chain, cv.chain...)
					if addResolved(seen, info, resolvedViolation{
						pos:     entry.pos,
						leafPos: cv.leafPos,
						origin:  cv.origin,
						message: cv.message,
						chain:   chain,
					}) {
						changed = true
					}
				}
			}
		}
	}
}

func addResolved(seen map[*funcInfo]map[resolvedKey]bool, info *funcInfo, v resolvedViolation) bool {
	if seen[info] == nil {
		seen[info] = make(map[resolvedKey]bool)
	}
	key := resolvedKey{
		pos:     v.pos,
		leafPos: v.leafPos,
		origin:  v.origin,
		message: v.message,
	}
	if seen[info][key] {
		return false
	}
	seen[info][key] = true
	info.resolvedResult = append(info.resolvedResult, v)
	return true
}

func sortedFuncInfos(infoMap map[*types.Func]*funcInfo) []*funcInfo {
	infos := make([]*funcInfo, 0, len(infoMap))
	for _, info := range infoMap {
		infos = append(infos, info)
	}
	sort.Slice(infos, func(i, j int) bool {
		return infos[i].fn.FullName() < infos[j].fn.FullName()
	})
	return infos
}

func sortedCallees(calls map[*funcInfo]token.Pos) []calleeEntry {
	callees := make([]calleeEntry, 0, len(calls))
	for callee, pos := range calls {
		callees = append(callees, calleeEntry{info: callee, pos: pos})
	}
	sort.Slice(callees, func(i, j int) bool {
		if callees[i].info.fn.FullName() == callees[j].info.fn.FullName() {
			return callees[i].pos < callees[j].pos
		}
		return callees[i].info.fn.FullName() < callees[j].info.fn.FullName()
	})
	return callees
}
