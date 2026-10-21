// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package workflowtest

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/bcmsim"
)

func TestCleanupKeepsPostgresAliveUntilChildStops(t *testing.T) {
	var address string
	process := &stubChildProcess{}
	t.Run("owner", func(t *testing.T) {
		environment := &Environment{
			process: process, processDone: make(chan struct{}), cleanupFailure: t.Errorf,
		}
		process.onSignal = func() {
			defer close(environment.processDone)
			connection, err := net.DialTimeout("tcp", address, time.Second)
			if err != nil {
				t.Errorf("PostgreSQL stopped before the child was signaled: %v", err)
				return
			}
			connection.Close()
		}
		// Match startAttempt: register environment ownership before acquisition.
		t.Cleanup(environment.Close)
		environment.postgres = defaultEnvironmentDependencies().acquirePostgres(t)
		parsed, err := url.Parse(environment.postgres.GetConnectionURL())
		if err != nil {
			t.Fatal(err)
		}
		address = parsed.Host
	})
	if got := process.signalCalls.Load(); got != 1 {
		t.Fatalf("child signals = %d, want 1", got)
	}
	assertAddressesReleased(t, []string{address})
}

func TestCloseReportsPostgresFailureAndContinuesCleanup(t *testing.T) {
	diagnostics, err := newDiagnosticWriter(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(diagnostics.Close)
	var failures []string
	environment := &Environment{
		postgres:    &stubPostgres{shutdownErr: errors.New("injected stop failure")},
		diagnostics: diagnostics,
		cleanupFailure: func(format string, values ...any) {
			failures = append(failures, fmt.Sprintf(format, values...))
		},
	}
	environment.Close()
	environment.Close()
	if len(failures) != 1 || failures[0] != "PostgreSQL shutdown failed: injected stop failure" {
		t.Fatalf("cleanup failures = %v, want the PostgreSQL error once", failures)
	}
	if !strings.Contains(environment.Diagnostics(), "injected stop failure") {
		t.Error("cleanup error missing from diagnostics")
	}
	if diagnostics.file != nil {
		t.Error("PostgreSQL failure prevented diagnostics cleanup")
	}
}

func TestLifecycleDoesNotRetryMalformedConfigWithOccupiedAddress(t *testing.T) {
	resolved, err := resolveTestRunfiles()
	if err != nil {
		t.Fatal(err)
	}
	resolved.configReplacement = func(string) string { return "[invalid" }
	var attempts atomic.Int32
	var postgresShutdowns atomic.Int32
	var temporalShutdowns atomic.Int32
	dependencies := defaultEnvironmentDependencies()
	acquirePostgres := dependencies.acquirePostgres
	dependencies.acquirePostgres = func(t *testing.T) postgresServer {
		return &trackedPostgres{postgresServer: acquirePostgres(t), shutdowns: &postgresShutdowns}
	}
	acquireTemporal := dependencies.acquireTemporal
	dependencies.acquireTemporal = func(t *testing.T) (temporalServer, error) {
		temporal, acquireErr := acquireTemporal(t)
		if acquireErr != nil {
			return nil, acquireErr
		}
		return &trackedTemporal{temporalServer: temporal, shutdowns: &temporalShutdowns}, nil
	}
	dependencies.beforeMaestroStart = func(_ int) (int, func(), error) {
		attempts.Add(1)
		listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
		if listenErr != nil {
			return 0, nil, fmt.Errorf("occupy Maestro address during malformed-config startup: %w", listenErr)
		}
		return listener.Addr().(*net.TCPAddr).Port, func() { _ = listener.Close() }, nil
	}
	_, err = startWithDependencies(t, bcmsim.New(), resolved, dependencies)
	var startupFailure *startupError
	if !errors.As(err, &startupFailure) {
		t.Fatalf("start() error = %v, want startupError", err)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("Maestro startup attempts = %d, want 1 for malformed configuration", got)
	}
	if got := postgresShutdowns.Load(); got != 1 {
		t.Fatalf("PostgreSQL shutdowns = %d, want 1", got)
	}
	if got := temporalShutdowns.Load(); got != 1 {
		t.Fatalf("Temporal shutdowns = %d, want 1", got)
	}
	if !strings.Contains(startupFailure.diagnostics, "cannot parse TOML config") {
		t.Fatalf("startup diagnostics do not preserve the child error:\n%s", startupFailure.diagnostics)
	}
	if isMaestroBindFailure(err) {
		t.Fatalf("malformed configuration with unrelated occupied address was classified as retryable: %v", err)
	}
	assertAddressesReleased(t, startupFailure.addresses)
}

func TestLifecycleRetriesMaestroBindFailure(t *testing.T) {
	resolved, err := resolveTestRunfiles()
	if err != nil {
		t.Fatal(err)
	}

	dependencies := defaultEnvironmentDependencies()
	var attempts atomic.Int32
	var postgresAcquisitions atomic.Int32
	var postgresShutdowns atomic.Int32
	var temporalAcquisitions atomic.Int32
	var temporalShutdowns atomic.Int32
	var failedAttemptAddresses []string

	acquirePostgres := dependencies.acquirePostgres
	dependencies.acquirePostgres = func(t *testing.T) postgresServer {
		postgres := acquirePostgres(t)
		postgresAcquisitions.Add(1)
		if parsed, parseErr := url.Parse(postgres.GetConnectionURL()); parseErr == nil {
			failedAttemptAddresses = append(failedAttemptAddresses, parsed.Host)
		}
		return &trackedPostgres{postgresServer: postgres, shutdowns: &postgresShutdowns}
	}
	acquireTemporal := dependencies.acquireTemporal
	dependencies.acquireTemporal = func(t *testing.T) (temporalServer, error) {
		temporal, acquireErr := acquireTemporal(t)
		if acquireErr != nil {
			return nil, acquireErr
		}
		temporalAcquisitions.Add(1)
		failedAttemptAddresses = append(failedAttemptAddresses, temporal.GetAddress())
		return &trackedTemporal{temporalServer: temporal, shutdowns: &temporalShutdowns}, nil
	}
	dependencies.beforeMaestroStart = func(port int) (int, func(), error) {
		if attempts.Add(1) != 1 {
			return port, nil, nil
		}
		// Keep the selected port bound so another process cannot claim it before the child starts.
		listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
		if listenErr != nil {
			return 0, nil, fmt.Errorf("occupy first Maestro address: %w", listenErr)
		}
		failedAttemptAddresses = append(failedAttemptAddresses, listener.Addr().String())
		return listener.Addr().(*net.TCPAddr).Port, func() { _ = listener.Close() }, nil
	}

	environment, err := startWithDependencies(t, bcmsim.New(), resolved, dependencies)
	if err != nil {
		t.Fatalf("startWithDependencies() after bind retry: %v", err)
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("Maestro startup attempts = %d, want 2", got)
	}
	if got := postgresAcquisitions.Load(); got != 2 {
		t.Fatalf("PostgreSQL acquisitions = %d, want 2", got)
	}
	if got := temporalAcquisitions.Load(); got != 2 {
		t.Fatalf("Temporal acquisitions = %d, want 2", got)
	}
	if got := postgresShutdowns.Load(); got != 1 {
		t.Fatalf("PostgreSQL shutdowns before successful environment close = %d, want 1", got)
	}
	if got := temporalShutdowns.Load(); got != 1 {
		t.Fatalf("Temporal shutdowns before successful environment close = %d, want 1", got)
	}
	for _, detail := range []string{
		"Maestro startup bind attempt 1 failed",
		"production Maestro child reported address already in use",
		"address already in use",
	} {
		if !strings.Contains(environment.Diagnostics(), detail) {
			t.Fatalf("retained diagnostics do not contain %q:\n%s", detail, environment.Diagnostics())
		}
	}
	assertAddressesReleased(t, failedAttemptAddresses[:3])

	addresses := environment.resourceAddresses()
	environment.Close()
	if got := postgresShutdowns.Load(); got != 2 {
		t.Fatalf("PostgreSQL shutdowns after successful environment close = %d, want 2", got)
	}
	if got := temporalShutdowns.Load(); got != 2 {
		t.Fatalf("Temporal shutdowns after successful environment close = %d, want 2", got)
	}
	assertAddressesReleased(t, addresses)
}

func TestClassifyMaestroStartupErrorDoesNotRetryLiveChildListener(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	processDone := make(chan struct{})
	address := listener.Addr().String()
	readinessFailure := errors.New("injected readiness failure")
	bindLikeDiagnostics := fmt.Sprintf("error listening on %s: listen tcp %s: bind: address already in use", address, address)
	classified := classifyMaestroStartupError(processDone, address, readinessFailure, bindLikeDiagnostics)
	if classified != readinessFailure {
		t.Fatalf("classifyMaestroStartupError() error = %v, want original readiness failure", classified)
	}
	var bindFailure *maestroBindFailure
	if errors.As(classified, &bindFailure) {
		t.Fatalf("live child's listener was classified as typed bind failure: %v", classified)
	}
	if isMaestroBindFailure(classified) {
		t.Fatalf("live child's listener was classified as retryable: %v", classified)
	}
}

func TestIsMaestroBindFailureIgnoresUntypedDiagnostics(t *testing.T) {
	startupFailure := &startupError{
		cause:       errors.New("injected non-bind failure"),
		diagnostics: "error listening on 127.0.0.1:1234: bind: address already in use",
	}
	if isMaestroBindFailure(startupFailure) {
		t.Fatalf("untyped bind-like diagnostics were classified as retryable: %v", startupFailure)
	}
}

func TestLifecycleCleanupAfterReadinessFailure(t *testing.T) {
	resolved, err := resolveTestRunfiles()
	if err != nil {
		t.Fatal(err)
	}
	environment, err := start(t, bcmsim.New(), resolved)
	if err != nil {
		t.Fatal(err)
	}
	addresses := environment.resourceAddresses()

	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, environment.BaseURL+"/api/v1/script/missing.star", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := environment.httpClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	body, err := readResponse(response)
	if err != nil {
		t.Fatal(err)
	}
	assertionFailure := unexpectedStatus("post-readiness assertion", response.StatusCode, body)
	if !strings.Contains(assertionFailure.Error(), "HTTP 404") || !strings.Contains(assertionFailure.Error(), strings.TrimSpace(string(body))) {
		t.Fatalf("post-readiness failure lost HTTP status/body detail: %v", assertionFailure)
	}

	environment.Close()
	if !strings.Contains(environment.Diagnostics(), "Maestro status ready") {
		t.Fatalf("diagnostics do not retain readiness evidence:\n%s", environment.Diagnostics())
	}
	assertAddressesReleased(t, addresses)
}

func TestLifecycleCleanupAfterTemporalAcquisitionError(t *testing.T) {
	postgresShutdown := make(chan struct{})
	dependencies := environmentDependencies{
		acquirePostgres: func(*testing.T) postgresServer {
			return &stubPostgres{shutdown: func() { close(postgresShutdown) }}
		},
		acquireTemporal: func(*testing.T) (temporalServer, error) {
			return nil, errors.New("injected Temporal acquisition failure")
		},
	}

	_, err := startWithDependencies(t, bcmsim.New(), inputs{}, dependencies)
	if err == nil || !strings.Contains(err.Error(), "injected Temporal acquisition failure") {
		t.Fatalf("startWithDependencies() error = %v, want injected Temporal acquisition failure", err)
	}
	assertChannelClosed(t, postgresShutdown, "PostgreSQL shutdown after Temporal acquisition error")
}

func TestLifecycleCleanupAfterFailNowDuringTemporalAcquisition(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test executable: %v", err)
	}
	marker := filepath.Join(t.TempDir(), "postgres-shutdown")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "-test.run=^TestLifecycleFailNowHelper$")
	command.Env = append(os.Environ(),
		"MAESTRO_WORKFLOW_TEST_FAILNOW_HELPER=1",
		"MAESTRO_WORKFLOW_TEST_FAILNOW_MARKER="+marker,
	)
	output, commandErr := command.CombinedOutput()
	if commandErr == nil {
		t.Fatalf("FailNow helper succeeded, want failed test; output:\n%s", output)
	}
	if ctx.Err() != nil {
		t.Fatalf("FailNow helper exceeded deadline: %v; output:\n%s", ctx.Err(), output)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("PostgreSQL shutdown marker after FailNow: %v; output:\n%s", err, output)
	}
}

func TestLifecycleFailNowHelper(t *testing.T) {
	if os.Getenv("MAESTRO_WORKFLOW_TEST_FAILNOW_HELPER") != "1" {
		t.Skip("helper process only")
	}
	marker := os.Getenv("MAESTRO_WORKFLOW_TEST_FAILNOW_MARKER")
	dependencies := environmentDependencies{
		acquirePostgres: func(*testing.T) postgresServer {
			return &stubPostgres{shutdown: func() {
				_ = os.WriteFile(marker, []byte("closed"), 0o600)
			}}
		},
		acquireTemporal: func(t *testing.T) (temporalServer, error) {
			t.FailNow()
			return nil, nil
		},
	}

	_, _ = startWithDependencies(t, bcmsim.New(), inputs{}, dependencies)
}

func TestCloseContinuesAfterDependencyShutdownTimeouts(t *testing.T) {
	const deadline = 20 * time.Millisecond
	temporalRelease := make(chan struct{})
	postgresRelease := make(chan struct{})
	temporalStarted := make(chan struct{})
	postgresStarted := make(chan struct{})
	temporalDone := make(chan struct{})
	postgresDone := make(chan struct{})
	var cleanupFailures []string
	t.Cleanup(func() {
		close(temporalRelease)
		close(postgresRelease)
		assertChannelClosed(t, temporalDone, "Temporal shutdown completion")
		assertChannelClosed(t, postgresDone, "PostgreSQL shutdown completion")
	})

	environment := &Environment{
		cleanupTimeout: deadline,
		diagnostics:    &diagnosticWriter{},
		cleanupFailure: func(format string, values ...any) {
			cleanupFailures = append(cleanupFailures, fmt.Sprintf(format, values...))
		},
		temporal: &stubTemporal{shutdown: func() {
			defer close(temporalDone)
			close(temporalStarted)
			<-temporalRelease
		}},
		postgres: &stubPostgres{shutdown: func() {
			defer close(postgresDone)
			close(postgresStarted)
			<-postgresRelease
		}},
	}

	started := time.Now()
	environment.Close()
	if elapsed := time.Since(started); elapsed > 10*deadline {
		t.Fatalf("Close() elapsed = %s, want at most %s", elapsed, 10*deadline)
	}
	assertChannelClosed(t, temporalStarted, "Temporal shutdown start")
	assertChannelClosed(t, postgresStarted, "PostgreSQL shutdown start")
	for _, diagnostic := range []string{"Temporal shutdown timed out", "PostgreSQL shutdown timed out"} {
		if !strings.Contains(environment.Diagnostics(), diagnostic) {
			t.Fatalf("diagnostics do not contain %q:\n%s", diagnostic, environment.Diagnostics())
		}
	}
	if got, want := strings.Join(cleanupFailures, "\n"), "Temporal shutdown timed out after 20ms\nPostgreSQL shutdown timed out after 20ms"; got != want {
		t.Fatalf("cleanup failures = %q, want %q", got, want)
	}
}

func TestCloseBoundsGracefulAndPostKillWaits(t *testing.T) {
	const deadline = 20 * time.Millisecond
	process := &stubChildProcess{}
	temporalShutdown := make(chan struct{})
	var cleanupFailures []string
	environment := &Environment{
		cleanupTimeout: deadline,
		diagnostics:    &diagnosticWriter{},
		process:        process,
		processDone:    make(chan struct{}),
		cleanupFailure: func(format string, values ...any) {
			cleanupFailures = append(cleanupFailures, fmt.Sprintf(format, values...))
		},
		temporal: &stubTemporal{shutdown: func() {
			close(temporalShutdown)
		}},
	}

	started := time.Now()
	environment.Close()
	if elapsed := time.Since(started); elapsed > 10*deadline {
		t.Fatalf("Close() elapsed = %s, want at most %s", elapsed, 10*deadline)
	}
	if got := process.signalCalls.Load(); got != 1 {
		t.Fatalf("Signal() calls = %d, want 1", got)
	}
	if got := process.killCalls.Load(); got != 1 {
		t.Fatalf("Kill() calls = %d, want 1", got)
	}
	assertChannelClosed(t, temporalShutdown, "Temporal shutdown after post-kill wait timeout")
	for _, diagnostic := range []string{
		"forcing Maestro child termination after graceful deadline",
		"Maestro child wait timed out after forced termination",
	} {
		if !strings.Contains(environment.Diagnostics(), diagnostic) {
			t.Fatalf("diagnostics do not contain %q:\n%s", diagnostic, environment.Diagnostics())
		}
	}
	if got, want := strings.Join(cleanupFailures, "\n"), "Maestro child did not exit within 20ms after forced termination"; got != want {
		t.Fatalf("cleanup failures = %q, want %q", got, want)
	}
}

func TestMaestroEnvironmentSelectsLoopback(t *testing.T) {
	environment := maestroEnvironment("config", "script.star", "database", "temporal", "namespace", 1234, "temporary")
	for _, entry := range environment {
		if entry == "MAESTRO_LISTEN_ADDRESS=127.0.0.1" {
			return
		}
	}
	t.Fatalf("maestroEnvironment() does not select the loopback listen address: %v", environment)
}

func (environment *Environment) resourceAddresses() []string {
	addresses := []string{strings.TrimPrefix(environment.BaseURL, "http://")}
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
	return addresses
}

func assertAddressesReleased(t *testing.T, addresses []string) {
	t.Helper()
	for _, address := range addresses {
		address = strings.TrimPrefix(address, "http://")
		if address == "" {
			continue
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		if err := awaitAddressReleased(ctx, address); err != nil {
			cancel()
			t.Errorf("resource address %s was not released: %v", address, err)
			continue
		}
		cancel()
	}
}

func awaitAddressReleased(ctx context.Context, address string) error {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	var lastErr error
	for {
		listener, err := net.Listen("tcp", address)
		if err == nil {
			return listener.Close()
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), lastErr)
		case <-ticker.C:
		}
	}
}

func assertChannelClosed(t *testing.T, channel <-chan struct{}, name string) {
	t.Helper()
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-channel:
	case <-timer.C:
		t.Fatalf("%s did not complete within one second", name)
	}
}

type stubPostgres struct {
	connectionURL string
	shutdown      func()
	shutdownErr   error
}

func (postgres *stubPostgres) GetConnectionURL() string { return postgres.connectionURL }
func (postgres *stubPostgres) Shutdown() error {
	if postgres.shutdown != nil {
		postgres.shutdown()
	}
	return postgres.shutdownErr
}

type stubTemporal struct {
	address  string
	shutdown func()
}

func (temporal *stubTemporal) GetAddress() string { return temporal.address }
func (temporal *stubTemporal) Shutdown() {
	if temporal.shutdown != nil {
		temporal.shutdown()
	}
}

type stubChildProcess struct {
	signalCalls atomic.Int32
	killCalls   atomic.Int32
	onSignal    func()
}

type trackedPostgres struct {
	postgresServer
	shutdowns *atomic.Int32
}

func (postgres *trackedPostgres) Shutdown() error {
	postgres.shutdowns.Add(1)
	return postgres.postgresServer.Shutdown()
}

type trackedTemporal struct {
	temporalServer
	shutdowns *atomic.Int32
}

func (temporal *trackedTemporal) Shutdown() {
	temporal.shutdowns.Add(1)
	temporal.temporalServer.Shutdown()
}

func (process *stubChildProcess) Signal(os.Signal) error {
	process.signalCalls.Add(1)
	if process.onSignal != nil {
		process.onSignal()
	}
	return nil
}

func (process *stubChildProcess) Kill() error {
	process.killCalls.Add(1)
	return nil
}
