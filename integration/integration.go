// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lmittmann/tint"
	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/log"

	"github.com/dsx-ai-factory/remediation-orchestrator/moduleloader"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptworkflow"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/testenv"
)

type miniSlurm interface {
	Stop()
	ExecController(args ...string) (string, error)
}

// TestEnvironment keeps Go assertions and runfiles conveniences outside the reusable core.
type TestEnvironment struct {
	*testenv.Environment
	T          *testing.T
	Config     TestConfig
	Simulators map[string]interface{}
	MiniSlurm  miniSlurm

	ctx              context.Context
	logger           *slog.Logger
	clusterID        string
	datacenterID     string
	runtimeBuilder   scriptworkflow.RuntimeBuilder
	tenantConfigTOML string
}

// TestConfig retains Go-typed hooks; their adapters bind the partially initialized
// core before callbacks access it through TestEnvironment.
type TestConfig struct {
	*testenv.Config
	SetupEnvBeforeServerListenHook func(*TestEnvironment)
	SetupEnvBeforeWorkerStartHook  func(*TestEnvironment) error
}

// TestOption is a functional option for configuring the test environment
type TestOption func(*TestEnvironment)

func WithClusterIDTestOption(clusterID string) TestOption {
	return func(env *TestEnvironment) {
		env.clusterID = clusterID
	}
}

func WithDatacenterIDTestOption(datacenterID string) TestOption {
	return func(env *TestEnvironment) {
		env.datacenterID = datacenterID
	}
}

// WithTimeout configures the environment's context timeout
func WithTimeout(timeout time.Duration) TestOption {
	return func(env *TestEnvironment) {
		env.Config.Timeout = timeout
	}
}

// WithDynamicModuleLoading enables the dynamic module loading path.
// Module config is stored in the tenant DB and loaded at workflow runtime
// instead of being loaded statically at startup.
func WithDynamicModuleLoading() TestOption {
	return func(env *TestEnvironment) {
		env.Config.UseDynamicModuleLoading = true
	}
}

// WithRawTOMLOverrides covers tenant configuration that typed test options do not
// expose. For example, path-tenant authorization reads RBAC from tenant TOML,
// so WithTestUserRole alone cannot configure it.
// Overrides are merged in order, with later values taking precedence.
func WithRawTOMLOverrides(overrides ...string) TestOption {
	return func(env *TestEnvironment) {
		env.Config.RawTOMLOverrides = append(env.Config.RawTOMLOverrides, overrides...)
	}
}

func WithTenantWorkflowMode(mode workflowexec.Mode) TestOption {
	return func(env *TestEnvironment) {
		env.Config.TenantWorkflowMode = &mode
	}
}

func WithAdditionalDynamicModuleSpec(specFn moduleloader.ModuleSpecConstructor) TestOption {
	return func(env *TestEnvironment) {
		env.Config.DynamicDefinitionOptions = append(
			env.Config.DynamicDefinitionOptions,
			moduleloader.WithAdditionalModuleSpec(specFn),
		)
	}
}

func WithSetupEnvBeforeWorkerStartHook(hook func(*TestEnvironment) error) TestOption {
	return func(env *TestEnvironment) {
		env.Config.SetupEnvBeforeWorkerStartHook = hook
	}
}

func WithAuthorizer(a authz.Authorizer) TestOption {
	return func(env *TestEnvironment) { env.Config.Authorizer = a }
}

// WithTestUserRole configures the test HTTP server to inject a per-request role
// for the hardcoded test user, bypassing tenant group-mapping resolution. When a
// Playwright test sets the X-Test-Role request header, that value takes precedence
// over the default. If role is empty, "viewer" is used.
//
// This option implicitly enables WithAuthorizer(NewRBACAuthorizer()) when no
// authorizer has been configured yet.
func WithTestUserRole(role string) TestOption {
	return func(env *TestEnvironment) {
		if role == "" {
			role = "viewer"
		}
		env.Config.TestUserRole = role
		if env.Config.Authorizer == nil {
			env.Config.Authorizer = authz.NewRBACAuthorizer("ui-test-site-admins")
		}
	}
}

// NewTestEnvironment preserves the Go-test API while using the native environment.
func NewTestEnvironment(t *testing.T, opts ...TestOption) *TestEnvironment {
	t.Helper()
	env := &TestEnvironment{
		T: t,
		logger: slogt.New(t, slogt.Factory(func(w io.Writer) slog.Handler {
			return tint.NewHandler(w, &tint.Options{Level: slog.LevelInfo})
		})),
		Config: TestConfig{Config: &testenv.Config{
			TestName:                t.Name(),
			ModuleConfigs:           make(map[string]string),
			AdditionalModuleConfigs: make(map[string]string),
			Scripts:                 make(map[string]string),
		}},
		Simulators: make(map[string]interface{}),
	}
	for _, opt := range opts {
		opt(env)
	}
	cfg := *env.Config.Config
	var err error
	if !cfg.MockDB {
		cfg.PostgreSQL, err = dbtest.PostgresConfig(true)
		if err != nil {
			t.Fatal(err)
		}
	}
	cfg.TemporalServer, err = temporaltest.GetSharedServer(t.Context(), env.logger)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Simulators = make(map[string]testenv.Simulator, len(env.Simulators))
	for name, sim := range env.Simulators {
		cfg.Simulators[name] = goTestSimulator{t: t, simulator: sim}
	}
	if hook := env.Config.SetupEnvBeforeServerListenHook; hook != nil {
		cfg.SetupEnvBeforeServerListenHook = func(inner *testenv.Environment) {
			env.bind(inner)
			hook(env)
		}
	}
	if hook := env.Config.SetupEnvBeforeWorkerStartHook; hook != nil {
		cfg.SetupEnvBeforeWorkerStartHook = func(inner *testenv.Environment) error {
			env.bind(inner)
			return hook(env)
		}
	}
	// Test cleanup callbacks may still use the environment before env.Cleanup runs.
	inner, err := testenv.New(context.Background(), env.logger, cfg,
		testenv.WithClusterIDTestOption(env.clusterID),
		testenv.WithDatacenterIDTestOption(env.datacenterID),
	)
	if err != nil {
		t.Fatalf("initialize test environment: %v", err)
	}
	env.bind(inner)
	t.Cleanup(env.Cleanup)
	return env
}

func (env *TestEnvironment) bind(inner *testenv.Environment) {
	env.Environment = inner
	env.Config.Config = &inner.Config
	env.ctx = inner.Context()
	env.runtimeBuilder = inner.RuntimeBuilder()
	env.tenantConfigTOML = inner.TenantConfigTOML()
}

type goTestSimulator struct {
	t         *testing.T
	simulator interface{}
}

func (s goTestSimulator) Start(ctx context.Context) (string, string, func() error, error) {
	switch sim := s.simulator.(type) {
	case testenv.Simulator:
		return sim.Start(ctx)
	case ManagedSimulator:
		address, err := sim.Start(s.t)
		if err != nil {
			return "", "", nil, err
		}
		name, config, err := sim.GetModuleConfigSnippet(address)
		return name, config, nil, err
	case LocalSimulator:
		return (testenv.HTTPSimulator{Handler: sim}).Start(ctx)
	default:
		return "", "", nil, fmt.Errorf("unknown simulator type %T", sim)
	}
}

// startFakeArtifactoryServer starts a local HTTP server to serve the artifact,
// and returns the port it is listening on and a cleanup function.
// This function is not part of the TestEnvironment struct because it may be used before a TestEnvironment is created.
func startFakeArtifactoryServer(t *testing.T, artifactPath string) (int, func(), error) {
	// Verify the artifact exists
	_, err := os.Stat(artifactPath)
	if err != nil {
		return 0, nil, fmt.Errorf("artifact not found at %s: %w", artifactPath, err)
	}

	// Create HTTP server to serve the artifact
	mux := http.NewServeMux()

	// Serve the artifact at root (matches all paths)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// Read the entire file into memory to avoid sendfile syscall issues in sandbox
		fileData, readErr := os.ReadFile(artifactPath)
		if readErr != nil {
			http.Error(w, "File not found", http.StatusNotFound)
			return
		}

		// Set headers for artifact download
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(fileData)))
		w.Header().Set("Connection", "close")

		// Write file data directly
		_, writeErr := w.Write(fileData)
		if writeErr != nil {
			http.Error(w, "Failed to write response", http.StatusInternalServerError)
			return
		}
	})

	// Start server on a random port, bind to 0.0.0.0 so it's accessible from Docker containers
	listener, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		return 0, nil, fmt.Errorf("error creating listener for fake artifactory: %w", err)
	}

	server := &http.Server{Handler: mux}

	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			t.Logf("error starting fake artifactory server: %v", err)
		}
	}()

	// Get the port and construct URL accessible from Docker containers
	port := listener.Addr().(*net.TCPAddr).Port

	cleanup := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			t.Logf("error shutting down fake artifactory server: %v", err)
		}
	}

	return port, cleanup, nil
}

func (env *TestEnvironment) Cleanup() {
	if err := env.Close(); err != nil {
		env.T.Errorf("close test environment: %v", err)
	}
	if env.MiniSlurm != nil {
		env.MiniSlurm.Stop()
	}
}

type RunWorkflowOption func(*RunWorkflowOptions)

type RunWorkflowOptions struct {
	ClusterID    string
	DatacenterID string
	TenantUUID   string
	Actor        string
}

func WithClusterID(clusterID string) RunWorkflowOption {
	return func(o *RunWorkflowOptions) {
		o.ClusterID = clusterID
	}
}

func WithDatacenterID(datacenterID string) RunWorkflowOption {
	return func(o *RunWorkflowOptions) {
		o.DatacenterID = datacenterID
	}
}

func WithTenantUUID(tenantUUID string) RunWorkflowOption {
	return func(o *RunWorkflowOptions) {
		o.TenantUUID = tenantUUID
	}
}

// WithActor sets the actor identity for a test workflow run. The test HTTP
// server reads the X-Test-Actor header and injects identity.ForUser into
// the request context so activities downstream see a non-empty ActorID.
func WithActor(actor string) RunWorkflowOption {
	return func(o *RunWorkflowOptions) {
		o.Actor = actor
	}
}

// RunWorkflow executes a workflow and returns a handle to it
// Returns nil if the workflow execution was rejected due to max concurrency limits (HTTP 429)
func (env *TestEnvironment) RunWorkflow(scriptName, funcName string, args interface{}, opts ...RunWorkflowOption) client.WorkflowRun {
	var workflowOpts RunWorkflowOptions
	for _, opt := range opts {
		opt(&workflowOpts)
	}

	header := http.Header{}
	if workflowOpts.ClusterID != "" {
		header.Set("X-Maestro-Cluster-ID", workflowOpts.ClusterID)
	}

	if workflowOpts.DatacenterID != "" {
		header.Set("X-Maestro-Datacenter-ID", workflowOpts.DatacenterID)
	}

	if workflowOpts.TenantUUID != "" {
		header.Set("X-Tenant-UUID", workflowOpts.TenantUUID)
	}

	if workflowOpts.Actor != "" {
		header.Set(testenv.TestActorHeader, workflowOpts.Actor)
	}

	run, err := env.StartWorkflow(scriptName, funcName, args, header)
	if errors.Is(err, testenv.ErrWorkflowRejected) {
		env.T.Log(err)
		return nil
	}
	if err != nil {
		env.T.Fatal(err)
	}
	return run
}

// RunNativeWorkflow executes a native Go workflow (not a script workflow) and returns a handle to it
func (env *TestEnvironment) RunNativeWorkflow(workflowName string, args interface{}) client.WorkflowRun {
	// Generate a unique workflow ID
	workflowID := fmt.Sprintf("%s-%d", workflowName, time.Now().UnixNano())

	workflowRun, err := workflowexec.Global().Execute(
		env.ctx,
		env.TemporalService.GetClient(),
		workflowexec.GlobalStartRequest{
			ID: workflowID,
			Options: client.StartWorkflowOptions{
				TaskQueue: core.ScriptWorkflowName, // Using the same task queue as script workflows
			},
		},
		workflowName,
		args,
	)
	if err != nil {
		env.T.Fatalf("Failed to start native workflow %s: %v", workflowName, err)
	}

	return workflowRun
}

// RunDefaultTenantNativeWorkflow executes a tenant-owned native workflow under
// the explicitly selected default tenant.
func (env *TestEnvironment) RunDefaultTenantNativeWorkflow(workflowName string, args ...any) client.WorkflowRun {
	ctx := tenantcontext.WithTenantUUIDInContext(env.ctx, tenant.DefaultTenantUUID.String())
	ctx = tenantcontext.WithTenantIDInContext(ctx, tenant.DefaultTenantID)
	workflowID := fmt.Sprintf("%s-%d", workflowName, time.Now().UnixNano())

	workflowRun, err := env.TenantWorkflowExecutor.Execute(
		ctx,
		env.TemporalService.GetClient(),
		workflowexec.TenantStartRequest{
			ID: workflowexec.LogicalID(workflowID),
			Options: client.StartWorkflowOptions{
				TaskQueue: core.ScriptWorkflowName,
			},
		},
		workflowName,
		args...,
	)
	if err != nil {
		env.T.Fatalf("Failed to start default-tenant native workflow %s: %v", workflowName, err)
	}

	return workflowRun
}

func triggerBootstrapScheduleSync(t *testing.T, env *TestEnvironment, scheduleID string) *moduleloader.SyncModuleSchedulesResults {
	t.Helper()

	wfRun := temporaltest.TriggerScheduledWorkflowRun(t, t.Context(), env.TemporalService.GetClient(), scheduleID)
	var res moduleloader.SyncModuleSchedulesResults
	if err := wfRun.Get(t.Context(), &res); err != nil {
		t.Fatalf("couldn't get bootstrap schedule workflow run for %s: %v", scheduleID, err)
	}

	return &res
}

func (env *TestEnvironment) DebugWorkflow(cr client.WorkflowRun) {
	analysisLog, err := scriptworkflow.ReplayAndAnalyze(
		env.ctx,
		env.TemporalService.GetClient(),
		log.NewStructuredLogger(env.logger),
		env.Runtime,
		cr.GetID(),
		cr.GetRunID(),
		scriptworkflow.WithReplayLogging(true),
	)
	if err != nil {
		env.T.Fatalf("ReplayAndAnalyze failed: %v", err)
	}

	if analysisLog == nil {
		env.T.Fatal("analysisLog should not be nil")
	}
	defer analysisLog.Close()

	env.T.Logf("Workflow %s/%s", cr.GetID(), cr.GetRunID())
	env.T.Logf("Combined Script Workflow Analysis Complete")
	events, readErr := analysisLog.ReadEvents()
	if readErr != nil {
		env.T.Fatalf("ReadEvents failed: %v", readErr)
	}
	for _, event := range events {
		env.T.Logf("Event: %+v", event)
	}
}

// UpdateDynamicConfig updates the dynamic module config in the tenant store at runtime.
// It allows testing scenarios where config changes between workflow executions.
func (env *TestEnvironment) UpdateDynamicConfig(config string) {
	if env.TenantStore == nil {
		env.T.Fatalf("UpdateDynamicConfig: TenantStore is not available")
	}
	if err := env.TenantStore.UpsertDefaultTenant(env.ctx, tenant.DefaultTenantUUID, tenant.DefaultTenantID, config); err != nil {
		env.T.Fatalf("UpdateDynamicConfig: failed to upsert tenant config: %v", err)
	}
}

// CreateTestTenant creates a non-default tenant with the same module config
// generated during environment setup (from WithModuleConfig options) and returns its UUID.
func (env *TestEnvironment) CreateTestTenant(tenantID string) uuid.UUID {
	tenantUUID := uuid.New()
	env.upsertTestTenantWithConfig(tenantUUID, tenantID, "")
	return tenantUUID
}

func (env *TestEnvironment) upsertTestTenantWithConfig(tenantUUID uuid.UUID, tenantID, overrideTOML string) {
	configTOML := env.tenantConfigTOML
	if overrideTOML != "" {
		var err error
		configTOML, err = moduleloader.MergeConfigTOML(configTOML, overrideTOML)
		if err != nil {
			env.T.Fatalf("CreateTestTenant: failed to merge tenant config for %q: %v", tenantID, err)
		}
	}
	if err := env.TenantStore.UpsertDefaultTenant(env.Context(), tenantUUID, tenantID, configTOML); err != nil {
		env.T.Fatalf("CreateTestTenant: failed to create tenant %q: %v", tenantID, err)
	}
}

// registerTestTenant creates a tenant in the store. The tenant inherits the
// env's module configuration (set via WithModuleConfig) and gets
// tenant-specific datacenter/env_color overrides merged on top, so scripts
// loaded under a non-default tenant during validation see the same modules
// the test asked for.
func registerTestTenant(t *testing.T, env *TestEnvironment, tenantUUID uuid.UUID, tenantID string) {
	t.Helper()
	registerTestTenantWithConfig(t, env, tenantUUID, tenantID, "")
}

func registerTestTenantWithConfig(t *testing.T, env *TestEnvironment, tenantUUID uuid.UUID, tenantID, overrideTOML string) {
	t.Helper()
	baseTOML := fmt.Sprintf(`datacenter = %q
env_color = "#76b900"
`, tenantID)
	configTOML := baseTOML
	if overrideTOML != "" {
		var err error
		configTOML, err = moduleloader.MergeConfigTOML(baseTOML, overrideTOML)
		if err != nil {
			t.Fatalf("failed to merge tenant config override for %s: %v", tenantID, err)
		}
	}
	env.upsertTestTenantWithConfig(tenantUUID, tenantID, configTOML)
}

// WithScript adds a script to the environment
func WithScript(name, content string) TestOption {
	return func(env *TestEnvironment) {
		env.Config.Scripts[name] = content
	}
}

// WithModuleConfig adds a module configuration
func WithModuleConfig(moduleName, config string) TestOption {
	return func(env *TestEnvironment) {
		env.Config.ModuleConfigs[moduleName] = config
	}
}

// WithAdditionalConfig appends additional configuration to an existing module config.
// This is useful for adding extra settings to configs that are already generated by simulators.
// The additional config is applied after simulator configs are generated.
func WithAdditionalConfig(moduleName, additionalConfig string) TestOption {
	return func(env *TestEnvironment) {
		if env.Config.AdditionalModuleConfigs == nil {
			env.Config.AdditionalModuleConfigs = make(map[string]string)
		}
		env.Config.AdditionalModuleConfigs[moduleName] = additionalConfig
	}
}

// WithTOMLConfigFile reads a TOML config file and uses it as the base configuration.
// Individual module configs added via WithModuleConfig will be appended after and can override.
func WithTOMLConfigFile(path string) TestOption {
	return func(env *TestEnvironment) {
		content, err := os.ReadFile(path)
		if err != nil {
			env.T.Fatalf("Failed to read TOML config file %s: %v", path, err)
		}
		env.Config.RawTOMLConfig = string(content)
	}
}

func WithModule(moduleName string, module scriptrt.Module) TestOption {
	return func(env *TestEnvironment) {
		env.Config.AdditionalModules = append(env.Config.AdditionalModules,
			scriptrt.WithModule(moduleName, module),
		)
	}
}

// WithModuleLoadOptionsForTest supplies construction-only module dependencies.
func WithModuleLoadOptionsForTest(opts ...moduleloader.ModuleLoadOption) TestOption {
	return func(env *TestEnvironment) {
		env.Config.ModuleLoadOptions = append(env.Config.ModuleLoadOptions, opts...)
	}
}

func WithSimulator(name string, sim interface{}) TestOption {
	return func(env *TestEnvironment) {
		env.Simulators[name] = sim
	}
}

// WithMockDB configures the environment to use the mockstore
func WithMockDB() TestOption {
	return func(env *TestEnvironment) {
		env.Config.MockDB = true
	}
}

// WithSecrets configures secrets that should be detected by the secrets interceptor
func WithSecrets(secrets map[string]string) TestOption {
	return func(env *TestEnvironment) {
		env.Config.Secrets = secrets
	}
}

// WithHTTPPort configures the environment to use a specific HTTP port
func WithHTTPPort(port int) TestOption {
	return func(env *TestEnvironment) {
		env.Config.HTTPPort = port
	}
}

// WithHTTPListener configures the environment to use a pre-created HTTP listener.
// This avoids port race conditions in tests. The listener will be used and managed
// by the test environment.
func WithHTTPListener(listener net.Listener) TestOption {
	return func(env *TestEnvironment) {
		env.Config.HTTPListener = listener
	}
}

// WithMiniSlurm attaches a pre-started MiniSlurm cluster to the TestEnvironment.
// This allows starting MiniSlurm before the TestEnvironment to discover the SSH port,
// while ensuring cleanup is still handled by the TestEnvironment.
func WithMiniSlurm(ms miniSlurm) TestOption {
	return func(env *TestEnvironment) {
		env.MiniSlurm = ms
	}
}

// ExecuteStarlarkFunction executes a specific function from a Starlark script within a Temporal test workflow
func ExecuteStarlarkFunction[T any](
	t *testing.T,
	env *TestEnvironment,
	scriptName string,
	funcName string,
	args map[string]any,
) (T, error) {
	t.Helper()

	result, _, err := executeStarlarkFunction[T](t, env, scriptName, funcName, args)
	return result, err
}

// ExecuteStarlarkFunctionAndReplay executes a Starlark function and verifies
// that its completed Temporal workflow can be replayed deterministically.
func ExecuteStarlarkFunctionAndReplay[T any](
	t *testing.T,
	env *TestEnvironment,
	scriptName string,
	funcName string,
	args map[string]any,
) (T, error) {
	t.Helper()

	return executeStarlarkFunctionAndReplay[T](t, env, scriptName, funcName, args, env.ReplayExecuteFunctionWorkflow)
}

func executeStarlarkFunctionAndReplay[T any](
	t *testing.T,
	env *TestEnvironment,
	scriptName string,
	funcName string,
	args map[string]any,
	replay func(client.WorkflowRun) error,
) (T, error) {
	t.Helper()

	result, workflowRun, err := executeStarlarkFunction[T](t, env, scriptName, funcName, args)
	if err != nil {
		return result, err
	}

	if err := replay(workflowRun); err != nil {
		return result, fmt.Errorf("failed to replay Starlark function %s: %w", funcName, err)
	}

	return result, nil
}

func executeStarlarkFunction[T any](
	t *testing.T, env *TestEnvironment, scriptName, funcName string, args map[string]any,
) (T, client.WorkflowRun, error) {
	t.Helper()
	result, run, err := testenv.ExecuteStarlarkFunction[T](env.Environment, scriptName, funcName, args)
	// Only errors from a started workflow are outcomes the test can assert.
	if err != nil && run == nil {
		t.Fatal(err)
	}
	return result, run, err
}

// The host has a changing IP address, or none if you have no network access.
// Docker recommends you connect to the special DNS name host.docker.internal, which resolves to the internal IP address used by the host.
// https://docs.docker.com/desktop/features/networking/#i-want-to-connect-from-a-container-to-a-service-on-the-host
func getDockerHost() string {
	return "host.docker.internal"
}
