// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package workflowtest runs workflow assertions against a production Remediation Orchestrator
// binary and isolated local dependencies.
package workflowtest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bazelbuild/rules_go/go/runfiles"
	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/freeport"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporaltest"
	"github.com/dsx-ai-factory/remediation-orchestrator/testenv/postgres"
)

const (
	binaryRunfileEnv = "MAESTRO_WORKFLOW_TEST_BINARY"
	scriptRunfileEnv = "MAESTRO_WORKFLOW_TEST_SCRIPT"
	configRunfileEnv = "MAESTRO_WORKFLOW_TEST_CONFIG"

	simulatorURLPlaceholder = "{{SIMULATOR_URL}}"
	readinessTimeout        = 60 * time.Second
	requestTimeout          = 6 * time.Second
	cleanupStepTimeout      = 5 * time.Second
	maestroTestListenHost   = "127.0.0.1"
)

type temporalServer interface {
	GetAddress() string
	Shutdown()
}

type postgresServer interface {
	GetConnectionURL() string
	Shutdown() error
}

type childProcess interface {
	Signal(os.Signal) error
	Kill() error
}

type environmentDependencies struct {
	acquirePostgres    func(*testing.T) postgresServer
	acquireTemporal    func(*testing.T) (temporalServer, error)
	beforeMaestroStart func(int) (int, func(), error)
}

type testPostgres struct {
	server *postgres.Instance
}

func (postgres *testPostgres) GetConnectionURL() string { return postgres.server.ConnectionURL }
func (postgres *testPostgres) Shutdown() error          { return postgres.server.Close() }

// Environment owns one production Remediation Orchestrator child process and its isolated dependencies.
type Environment struct {
	BaseURL string

	httpClient *http.Client
	recorder   *requestRecorder

	postgres postgresServer
	temporal temporalServer

	simulatorServer   *http.Server
	simulatorListener net.Listener

	command     *exec.Cmd
	process     childProcess
	processDone chan struct{}
	processMu   sync.Mutex
	processErr  error

	diagnostics      *diagnosticWriter
	childDiagnostics *diagnosticCapture
	priorDiagnostics string
	cleanupTimeout   time.Duration
	cleanupFailure   func(string, ...any)

	closeOnce sync.Once
}

type inputs struct {
	binaryPath        string
	scriptPath        string
	configPath        string
	configReplacement func(string) string
}

func defaultEnvironmentDependencies() environmentDependencies {
	return environmentDependencies{
		acquirePostgres: func(t *testing.T) postgresServer {
			t.Helper()
			cfg, err := dbtest.PostgresConfig(true)
			if err != nil {
				t.Fatal(err)
			}
			// Environment.Close must stop Remediation Orchestrator before its database.
			server, err := postgres.Start(t.Context(), cfg)
			if err != nil {
				t.Fatalf("start PostgreSQL: %v", err)
			}
			return &testPostgres{server: server}
		},
		acquireTemporal: func(t *testing.T) (temporalServer, error) {
			return temporaltest.SetupInProcessTemporal(slogt.New(t))
		},
	}
}

type startupError struct {
	cause       error
	diagnostics string
	addresses   []string
}

func (e *startupError) Error() string {
	return fmt.Sprintf("%v\nMaestro diagnostics:\n%s", e.cause, e.diagnostics)
}

func (e *startupError) Unwrap() error { return e.cause }

type maestroBindFailure struct {
	address string
	cause   error
}

func (e *maestroBindFailure) Error() string {
	return fmt.Sprintf("production Maestro child reported address already in use at %s: %v", e.address, e.cause)
}

func (e *maestroBindFailure) Unwrap() error { return e.cause }

// New starts an isolated environment using the inputs declared by the
// maestro_workflow_test Bazel macro.
func New(t *testing.T, simulator http.Handler) *Environment {
	t.Helper()

	resolved, err := resolveTestRunfiles()
	if err != nil {
		t.Fatalf("resolve maestro_workflow_test inputs: %v", err)
	}
	environment, err := start(t, simulator, resolved)
	if err != nil {
		t.Fatalf("start Maestro workflow test environment: %v", err)
	}
	return environment
}

func resolveTestRunfiles() (inputs, error) {
	binaryPath, err := resolveRunfile(binaryRunfileEnv)
	if err != nil {
		return inputs{}, err
	}
	scriptPath, err := resolveRunfile(scriptRunfileEnv)
	if err != nil {
		return inputs{}, err
	}
	configPath, err := resolveRunfile(configRunfileEnv)
	if err != nil {
		return inputs{}, err
	}
	return inputs{
		binaryPath: binaryPath,
		scriptPath: scriptPath,
		configPath: configPath,
	}, nil
}

func resolveRunfile(environmentVariable string) (string, error) {
	runfile := os.Getenv(environmentVariable)
	if runfile == "" {
		return "", fmt.Errorf("%s is not set; invoke this test through maestro_workflow_test", environmentVariable)
	}
	path, err := runfiles.Rlocation(runfile)
	if err != nil {
		return "", fmt.Errorf("resolve %s runfile %q: %w", environmentVariable, runfile, err)
	}
	return path, nil
}

func start(t *testing.T, simulator http.Handler, in inputs) (_ *Environment, retErr error) {
	return startWithDependencies(t, simulator, in, defaultEnvironmentDependencies())
}

func startWithDependencies(t *testing.T, simulator http.Handler, in inputs, dependencies environmentDependencies) (_ *Environment, retErr error) {
	t.Helper()
	if simulator == nil {
		return nil, fmt.Errorf("simulator handler is required")
	}

	var environment *Environment
	var priorDiagnostics strings.Builder
	attempt := 0
	err := freeport.Find(func(maestroPort int) error {
		attempt++
		startedEnvironment, startErr := startAttempt(t, simulator, in, dependencies, maestroPort)
		if startErr != nil {
			if isMaestroBindFailure(startErr) {
				fmt.Fprintf(&priorDiagnostics, "Maestro startup bind attempt %d failed:\n%s\n", attempt, startErr)
			}
			return startErr
		}
		environment = startedEnvironment
		environment.priorDiagnostics = priorDiagnostics.String()
		return nil
	}, freeport.RetryIf(isMaestroBindFailure))
	if err != nil {
		if diagnostics := strings.TrimSpace(priorDiagnostics.String()); diagnostics != "" {
			return nil, fmt.Errorf("%w\nMaestro diagnostics from bind attempts:\n%s", err, diagnostics)
		}
		return nil, err
	}
	return environment, nil
}

func startAttempt(t *testing.T, simulator http.Handler, in inputs, dependencies environmentDependencies, maestroPort int) (_ *Environment, retErr error) {
	t.Helper()

	environment := &Environment{
		httpClient:     newHTTPClient(),
		processDone:    make(chan struct{}),
		cleanupTimeout: cleanupStepTimeout,
		cleanupFailure: t.Errorf,
	}
	t.Cleanup(environment.Close)
	startupSucceeded := false
	defer func() {
		if startupSucceeded {
			return
		}
		environment.Close()
		if retErr != nil {
			if _, ok := retErr.(*startupError); ok {
				return
			}
			retErr = environment.startupError(retErr)
		}
	}()

	diagnostics, err := newDiagnosticWriter(t)
	if err != nil {
		return nil, err
	}
	environment.diagnostics = diagnostics

	environment.postgres = dependencies.acquirePostgres(t)
	if environment.postgres == nil {
		return nil, fmt.Errorf("acquire PostgreSQL: returned nil server")
	}
	environment.temporal, err = dependencies.acquireTemporal(t)
	if err != nil {
		return nil, fmt.Errorf("acquire Temporal: %w", err)
	}
	if environment.temporal == nil {
		return nil, fmt.Errorf("acquire Temporal: returned nil server")
	}
	namespace, err := registerNamespace(environment.temporal.GetAddress())
	if err != nil {
		return nil, fmt.Errorf("register isolated Temporal namespace: %w", err)
	}

	recorder := newRequestRecorder(simulator)
	simulatorListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen for simulator: %w", err)
	}
	environment.recorder = recorder
	environment.simulatorListener = simulatorListener
	environment.simulatorServer = &http.Server{Handler: recorder}
	go func() {
		if serveErr := environment.simulatorServer.Serve(simulatorListener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			environment.diagnostics.WriteLine("simulator serve error", "error", serveErr)
		}
	}()

	configBytes, err := os.ReadFile(in.configPath)
	if err != nil {
		return nil, fmt.Errorf("read config fixture: %w", err)
	}
	configText := string(configBytes)
	if strings.Count(configText, simulatorURLPlaceholder) != 1 {
		return nil, fmt.Errorf("config fixture must contain %s exactly once", simulatorURLPlaceholder)
	}
	simulatorURL := "http://" + simulatorListener.Addr().String()
	configText = strings.Replace(configText, simulatorURLPlaceholder, simulatorURL, 1)
	if in.configReplacement != nil {
		configText = in.configReplacement(configText)
	}
	configPath := filepath.Join(t.TempDir(), "maestro.toml")
	if writeErr := os.WriteFile(configPath, []byte(configText), 0o600); writeErr != nil {
		return nil, fmt.Errorf("write generated Maestro config: %w", writeErr)
	}

	if dependencies.beforeMaestroStart != nil {
		var afterAttempt func()
		maestroPort, afterAttempt, err = dependencies.beforeMaestroStart(maestroPort)
		if err != nil {
			return nil, fmt.Errorf("prepare production Maestro child: %w", err)
		}
		if afterAttempt != nil {
			defer afterAttempt()
		}
	}
	maestroAddress := net.JoinHostPort(maestroTestListenHost, strconv.Itoa(maestroPort))
	environment.BaseURL = "http://" + maestroAddress

	environment.command = exec.Command(in.binaryPath)
	environment.command.Env = maestroEnvironment(configPath, in.scriptPath, environment.postgres.GetConnectionURL(), environment.temporal.GetAddress(), namespace, maestroPort, t.TempDir())
	environment.childDiagnostics = &diagnosticCapture{output: environment.diagnostics}
	environment.command.Stdout = environment.childDiagnostics
	environment.command.Stderr = environment.childDiagnostics
	if err := environment.command.Start(); err != nil {
		return nil, fmt.Errorf("start production Maestro child: %w", err)
	}
	environment.process = environment.command.Process
	environment.diagnostics.WriteLine("started production Maestro child", "pid", environment.command.Process.Pid)
	go func() {
		processErr := environment.command.Wait()
		environment.processMu.Lock()
		environment.processErr = processErr
		environment.processMu.Unlock()
		close(environment.processDone)
	}()

	readyCtx, cancel := context.WithTimeout(t.Context(), readinessTimeout)
	defer cancel()
	if err := environment.awaitReady(readyCtx); err != nil {
		return nil, environment.startupError(classifyMaestroStartupError(environment.processDone, maestroAddress, err, environment.childDiagnostics.String()))
	}
	environment.diagnostics.WriteLine("Maestro status ready", "url", environment.BaseURL+"/status")
	startupSucceeded = true
	return environment, nil
}

func isMaestroBindFailure(err error) bool {
	var bindFailure *maestroBindFailure
	return errors.As(err, &bindFailure)
}

func classifyMaestroStartupError(processDone <-chan struct{}, address string, cause error, diagnostics string) error {
	select {
	case <-processDone:
	default:
		return cause
	}

	prefix := "error listening on " + strings.ToLower(address) + ":"
	childReportedBindFailure := false
	for _, line := range strings.Split(strings.ToLower(diagnostics), "\n") {
		if strings.Contains(line, prefix) && strings.Contains(line, "address already in use") {
			childReportedBindFailure = true
			break
		}
	}
	if !childReportedBindFailure {
		return cause
	}
	return &maestroBindFailure{
		address: address,
		cause:   cause,
	}
}

func newHTTPClient() *http.Client {
	return &http.Client{
		Timeout: requestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func registerNamespace(address string) (string, error) {
	namespace := "workflowtest-" + uuid.NewString()
	namespaceClient, err := client.NewNamespaceClient(client.Options{HostPort: address})
	if err != nil {
		return "", err
	}
	defer namespaceClient.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = namespaceClient.Register(ctx, &workflowservice.RegisterNamespaceRequest{
		Namespace:                        namespace,
		WorkflowExecutionRetentionPeriod: durationpb.New(24 * time.Hour),
		Description:                      "Isolated namespace for a Maestro workflow test",
	})
	if err != nil {
		return "", err
	}
	return namespace, nil
}

func maestroEnvironment(configPath, scriptPath, databaseURL, temporalAddress, namespace string, port int, temporaryDirectory string) []string {
	environment := make([]string, 0, len(os.Environ())+16)
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "MAESTRO_") || strings.HasPrefix(entry, "BUILD_WORKSPACE_DIRECTORY=") {
			continue
		}
		environment = append(environment, entry)
	}
	return append(environment,
		"MAESTRO_CONFIG_FILE="+configPath,
		"MAESTRO_DB_CONNECTION_STRING="+databaseURL,
		"MAESTRO_DISABLE_NVPROXY_AUTH=true",
		"MAESTRO_DISABLE_STARTUP_SCHEMA_MIGRATIONS=true",
		"MAESTRO_ENABLE_PPROF=false",
		"MAESTRO_FRONTEND_DEV_SERVER_PORT=0",
		"MAESTRO_GO_MEMORY_LIMIT_RATIO=0",
		"MAESTRO_LISTEN_ADDRESS=127.0.0.1",
		"MAESTRO_LISTEN_PORT="+strconv.Itoa(port),
		"MAESTRO_LOAD_SCRIPTS_FROM_FOLDER="+filepath.Dir(scriptPath),
		"MAESTRO_OPEN_TELEMETRY_METRICS_DESTINATION=127.0.0.1:4318",
		"MAESTRO_OPEN_TELEMETRY_TRACES_DESTINATION=127.0.0.1:4318",
		"MAESTRO_REQUIRE_UI_AUTH=false",
		"MAESTRO_STATIC_DIR="+temporaryDirectory,
		"MAESTRO_TEMPORAL_NAMESPACE="+namespace,
		"MAESTRO_TEMPORAL_URI="+temporalAddress,
		"MAESTRO_USE_STRUCTURED_LOGGING=true",
	)
}

func (environment *Environment) awaitReady(ctx context.Context) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	var lastResponse string
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("GET /status did not become healthy within %s: %w; last response: %s", readinessTimeout, ctx.Err(), lastResponse)
		case <-environment.processDone:
			return fmt.Errorf("production Maestro child exited before readiness: %v", environment.getProcessError())
		default:
		}

		request, err := http.NewRequestWithContext(ctx, http.MethodGet, environment.BaseURL+"/status", nil)
		if err != nil {
			return err
		}
		response, err := environment.httpClient.Do(request)
		if err == nil {
			body, readErr := io.ReadAll(io.LimitReader(response.Body, 1<<20))
			response.Body.Close()
			if readErr != nil {
				return fmt.Errorf("read GET /status response: %w", readErr)
			}
			lastResponse = fmt.Sprintf("HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(body)))
			var result struct {
				Status string `json:"status"`
			}
			if response.StatusCode == http.StatusOK && json.Unmarshal(body, &result) == nil && result.Status == "ok" {
				return nil
			}
		} else {
			lastResponse = err.Error()
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("GET /status did not become healthy within %s: %w; last response: %s", readinessTimeout, ctx.Err(), lastResponse)
		case <-environment.processDone:
			return fmt.Errorf("production Maestro child exited before readiness: %v", environment.getProcessError())
		case <-ticker.C:
		}
	}
}

func (environment *Environment) startupError(cause error) *startupError {
	addresses := []string{environment.BaseURL}
	if environment.simulatorListener != nil {
		addresses = append(addresses, environment.simulatorListener.Addr().String())
	}
	if environment.temporal != nil {
		addresses = append(addresses, environment.temporal.GetAddress())
	}
	if environment.postgres != nil {
		if parsed, err := url.Parse(environment.postgres.GetConnectionURL()); err == nil {
			addresses = append(addresses, parsed.Host)
		}
	}
	return &startupError{
		cause:       cause,
		diagnostics: environment.Diagnostics(),
		addresses:   addresses,
	}
}

func (environment *Environment) getProcessError() error {
	environment.processMu.Lock()
	defer environment.processMu.Unlock()
	return environment.processErr
}

// SimulatorRequests returns an immutable snapshot of requests received by the
// caller-provided simulator.
func (environment *Environment) SimulatorRequests() []RecordedRequest {
	return environment.recorder.Requests()
}

// Diagnostics returns all continuously drained output captured so far.
func (environment *Environment) Diagnostics() string {
	if environment.diagnostics == nil {
		return environment.priorDiagnostics
	}
	return environment.priorDiagnostics + environment.diagnostics.String()
}

// Close releases the child and every dependency. It is safe to call repeatedly.
func (environment *Environment) Close() {
	environment.closeOnce.Do(func() {
		environment.stopChild()
		if environment.simulatorServer != nil {
			ctx, cancel := context.WithTimeout(context.Background(), environment.cleanupDeadline())
			if err := environment.simulatorServer.Shutdown(ctx); err != nil {
				environment.writeDiagnostic("simulator graceful shutdown failed", "error", err)
				environment.runBoundedCleanup("simulator forced shutdown", environment.simulatorServer.Close)
			}
			cancel()
		}
		if environment.temporal != nil {
			environment.runBoundedCleanup("Temporal shutdown", func() error {
				environment.temporal.Shutdown()
				return nil
			})
		}
		if environment.postgres != nil {
			environment.runBoundedCleanup("PostgreSQL shutdown", environment.postgres.Shutdown)
		}
		if environment.diagnostics != nil {
			environment.runBoundedCleanup("diagnostics close", func() error {
				environment.diagnostics.Close()
				return nil
			})
		}
	})
}

func (environment *Environment) stopChild() {
	if environment.process == nil {
		return
	}
	select {
	case <-environment.processDone:
		return
	default:
	}

	if err := environment.process.Signal(os.Interrupt); err != nil && !errors.Is(err, os.ErrProcessDone) {
		environment.writeDiagnostic("signal Maestro child", "error", err)
	}
	timer := time.NewTimer(environment.cleanupDeadline())
	defer timer.Stop()
	select {
	case <-environment.processDone:
		return
	case <-timer.C:
	}
	environment.writeDiagnostic("forcing Maestro child termination after graceful deadline")
	if err := environment.process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		environment.writeDiagnostic("kill Maestro child", "error", err)
	}
	timer.Reset(environment.cleanupDeadline())
	select {
	case <-environment.processDone:
	case <-timer.C:
		deadline := environment.cleanupDeadline()
		environment.writeDiagnostic("Maestro child wait timed out after forced termination", "timeout", deadline)
		environment.reportCleanupFailure("Maestro child did not exit within %s after forced termination", deadline)
	}
}

func (environment *Environment) runBoundedCleanup(name string, cleanup func() error) {
	// A timed-out cleanup can finish without blocking or reporting to an ended test.
	done := make(chan error, 1)
	go func() {
		defer close(done)
		done <- cleanup()
	}()

	timer := time.NewTimer(environment.cleanupDeadline())
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			environment.writeDiagnostic(name+" failed", "error", err)
			environment.reportCleanupFailure("%s failed: %v", name, err)
		}
	case <-timer.C:
		deadline := environment.cleanupDeadline()
		if name == "diagnostics close" {
			fmt.Fprintf(os.Stderr, "%s timed out after %s\n", name, deadline)
		} else {
			environment.writeDiagnostic(name+" timed out", "timeout", deadline)
		}
		environment.reportCleanupFailure("%s timed out after %s", name, deadline)
	}
}

func (environment *Environment) cleanupDeadline() time.Duration {
	if environment.cleanupTimeout > 0 {
		return environment.cleanupTimeout
	}
	return cleanupStepTimeout
}

func (environment *Environment) reportCleanupFailure(format string, values ...any) {
	if environment.cleanupFailure != nil {
		environment.cleanupFailure(format, values...)
	}
}

func (environment *Environment) writeDiagnostic(message string, values ...any) {
	if environment.diagnostics != nil {
		environment.diagnostics.WriteLine(message, values...)
	}
}

type diagnosticWriter struct {
	mu     sync.Mutex
	buffer bytes.Buffer
	file   *os.File
}

type diagnosticCapture struct {
	mu     sync.Mutex
	buffer bytes.Buffer
	output io.Writer
}

func (capture *diagnosticCapture) Write(data []byte) (int, error) {
	capture.mu.Lock()
	capture.buffer.Write(data)
	capture.mu.Unlock()
	return capture.output.Write(data)
}

func (capture *diagnosticCapture) String() string {
	capture.mu.Lock()
	defer capture.mu.Unlock()
	return capture.buffer.String()
}

func newDiagnosticWriter(t *testing.T) (*diagnosticWriter, error) {
	directory := os.Getenv("TEST_UNDECLARED_OUTPUTS_DIR")
	if directory == "" {
		directory = t.TempDir()
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return nil, fmt.Errorf("create diagnostics directory: %w", err)
	}
	file, err := os.CreateTemp(directory, "maestro-workflow-test-*.log")
	if err != nil {
		return nil, fmt.Errorf("create diagnostics file: %w", err)
	}
	return &diagnosticWriter{file: file}, nil
}

func (writer *diagnosticWriter) Write(data []byte) (int, error) {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	writer.buffer.Write(data)
	if writer.file != nil {
		if _, err := writer.file.Write(data); err != nil {
			return 0, err
		}
	}
	return os.Stdout.Write(data)
}

func (writer *diagnosticWriter) WriteLine(message string, values ...any) {
	record := slog.NewTextHandler(writer, &slog.HandlerOptions{Level: slog.LevelDebug})
	slog.New(record).Info(message, values...)
}

func (writer *diagnosticWriter) String() string {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	return writer.buffer.String()
}

func (writer *diagnosticWriter) Close() {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	if writer.file != nil {
		writer.file.Close()
		writer.file = nil
	}
}
