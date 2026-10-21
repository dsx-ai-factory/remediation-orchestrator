// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.
package nico

import (
	"context"
	"sort"
	"sync"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

// testScreeningOSName is the name the fixtures derive for the default run:
// the shared manifest and the shared CA key every reconciler test passes
// unless it says otherwise.
var testScreeningOSName = screeningFixtureName(nil)

// screeningFixtureName derives the definition name the way production does,
// so a test never hardcodes a hash. A nil t is allowed for package-level use;
// the fixtures are known good, so a render error there is a programming
// mistake and panics.
func screeningFixtureName(t *testing.T) string {
	if t != nil {
		t.Helper()
	}
	script, err := renderScreeningBootScript(testScreeningManifest())
	if err == nil {
		var userData string
		if userData, err = renderScreeningUserData(testScreeningCAKey); err == nil {
			return screeningOSName("maestro-screening-", testScreeningDigest, script, userData)
		}
	}
	if t == nil {
		panic(err)
	}
	t.Fatalf("screening fixtures do not render: %v", err)
	return ""
}

// lookupAnswer is what one listing returns. The fixtures below are functions
// so a test can mutate a row without touching the next test's copy.
type lookupAnswer []*OperatingSystem

func osRow(status string) *OperatingSystem {
	return &OperatingSystem{ID: "os-1", Name: testScreeningOSName, Type: OperatingSystemTypeIPXE, IsActive: true, Status: status}
}

func osMissing() lookupAnswer { return lookupAnswer{} }
func osReady() lookupAnswer   { return lookupAnswer{osRow(OperatingSystemStatusReady)} }
func osPending() lookupAnswer { return lookupAnswer{osRow(OperatingSystemStatusPending)} }
func osErrored() lookupAnswer { return lookupAnswer{osRow(OperatingSystemStatusError)} }

// osDeleting carries a status the API does not document for a definition;
// the reconciler must report it like any other non-Ready status.
func osDeleting() lookupAnswer { return lookupAnswer{osRow("Deleting")} }

// fakeScreeningNICo stands in for the four activities the reconciler calls.
// Each hall has a scripted sequence of listing answers; the last one repeats.
type fakeScreeningNICo struct {
	mu            sync.Mutex
	lookups       map[string][]lookupAnswer
	lookupErr     map[string]error
	create        map[string]CreateScreeningOperatingSystemResult
	createErr     map[string]error
	caPublicKey   string
	caErr         error
	manifest      *ScreeningImageManifest
	manifestErr   error
	lookupCalls   map[string]int
	createCalls   map[string]int
	manifestCalls int
	// wantName is the definition name the run under test must derive.
	wantName string
}

func newFakeScreeningNICo() *fakeScreeningNICo {
	return &fakeScreeningNICo{
		lookups:     map[string][]lookupAnswer{},
		lookupErr:   map[string]error{},
		create:      map[string]CreateScreeningOperatingSystemResult{},
		createErr:   map[string]error{},
		caPublicKey: testScreeningCAKey,
		manifest:    testScreeningManifest(),
		lookupCalls: map[string]int{},
		createCalls: map[string]int{},
		wantName:    testScreeningOSName,
	}
}

// list is the module's list_operating_systems activity as the reconciler
// sees it: iPXE definitions, tenant wide, so a site filter or another type
// is a wiring mistake and fails here.
func (f *fakeScreeningNICo) list(_ context.Context, args ListOperatingSystemsArgs) (*ListOperatingSystemsResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if args.Type != OperatingSystemTypeIPXE || args.SiteID != "" {
		return nil, temporal.NewNonRetryableApplicationError("listing must ask for iPXE definitions without a site filter, got type "+string(args.Type)+" site "+args.SiteID, nicoAPIErrorType, nil)
	}
	call := f.lookupCalls[args.DataHall]
	f.lookupCalls[args.DataHall]++
	if err := f.lookupErr[args.DataHall]; err != nil {
		return nil, err
	}
	answers := f.lookups[args.DataHall]
	if len(answers) == 0 {
		return nil, temporal.NewNonRetryableApplicationError("no scripted listing for "+args.DataHall, nicoAPIErrorType, nil)
	}
	rows := answers[min(call, len(answers)-1)]
	return &ListOperatingSystemsResult{Success: true, Cluster: args.DataHall, OperatingSystems: rows, Count: len(rows)}, nil
}

func (f *fakeScreeningNICo) createOS(_ context.Context, args CreateScreeningOperatingSystemArgs) (*CreateScreeningOperatingSystemResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createCalls[args.DataHall]++
	// The create must receive exactly what the run read, or every hall would
	// register a definition built from something else.
	if args.CAPublicKey != testScreeningCAKey {
		return nil, temporal.NewNonRetryableApplicationError("create received the wrong CA key", nicoAPIErrorType, nil)
	}
	if args.Manifest != *testScreeningManifest() {
		return nil, temporal.NewNonRetryableApplicationError("create received a manifest the run did not fetch", nicoAPIErrorType, nil)
	}
	if err := f.createErr[args.DataHall]; err != nil {
		return nil, err
	}
	result := f.create[args.DataHall]
	return &result, nil
}

// readCA also enforces the call's timeouts: the ssh activity registers on
// the module default, so the cap exists only if the workflow passes it.
func (f *fakeScreeningNICo) readCA(ctx context.Context, _ FetchSSHUserCAPublicKeyArgs) (*FetchSSHUserCAPublicKeyResult, error) {
	info := activity.GetInfo(ctx)
	if info.StartToCloseTimeout != screeningStepTimeout.StartToClose || info.ScheduleToCloseTimeout != screeningStepTimeout.ScheduleToClose {
		return nil, temporal.NewNonRetryableApplicationError("ca read must run on the step timeouts, got "+info.StartToCloseTimeout.String()+"/"+info.ScheduleToCloseTimeout.String(), nicoAPIErrorType, nil)
	}
	if f.caErr != nil {
		return nil, f.caErr
	}
	return &FetchSSHUserCAPublicKeyResult{PublicKey: f.caPublicKey}, nil
}

func (f *fakeScreeningNICo) fetchManifest(_ context.Context, args fetchScreeningImageManifestArgs) (*ScreeningImageManifest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.manifestCalls++
	if args.ManifestURL != testScreeningManifestURL {
		return nil, temporal.NewNonRetryableApplicationError("unexpected manifest url "+args.ManifestURL, nicoAPIErrorType, nil)
	}
	if f.manifestErr != nil {
		return nil, f.manifestErr
	}
	return f.manifest, nil
}

func (f *fakeScreeningNICo) calls(hall string) (lookups, creates int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lookupCalls[hall], f.createCalls[hall]
}

func nonRetryableFake(msg string) error {
	return temporal.NewNonRetryableApplicationError(msg, nicoAPIErrorType, nil)
}

func reconcilerModule() *Module {
	return &Module{
		createScreeningOSActFn:       temporalutil.NewExecuteActivityFunc[CreateScreeningOperatingSystemArgs, CreateScreeningOperatingSystemResult]("nico", "create_screening_operating_system", nil, screeningStepTimeout),
		listScreeningOSActFn:         temporalutil.NewExecuteActivityFunc[ListOperatingSystemsArgs, ListOperatingSystemsResult]("nico", "list_operating_systems", nil, screeningStepTimeout),
		fetchSSHUserCAPublicKeyActFn: temporalutil.NewExecuteActivityFunc[FetchSSHUserCAPublicKeyArgs, FetchSSHUserCAPublicKeyResult]("nico", "fetch_ssh_user_ca_public_key", nil, temporalutil.DefaultFastTimeout),
		fetchScreeningManifestActFn:  temporalutil.NewExecuteActivityFunc[fetchScreeningImageManifestArgs, ScreeningImageManifest]("nico", "fetch_screening_image_manifest", nil, screeningStepTimeout),
	}
}

// recordingWorker keeps what the module registers, so a test can run the
// module's own activity stubs against the real registrations instead of
// fakes. The mock worker discards registrations, which is why a stub that
// points at nothing passes every test built on it.
type recordingWorker struct {
	activities map[string]any
}

func newRecordingWorker() *recordingWorker { return &recordingWorker{activities: map[string]any{}} }

func (w *recordingWorker) names() []string {
	names := make([]string, 0, len(w.activities))
	for name := range w.activities {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (w *recordingWorker) RegisterWorkflow(string, any)          {}
func (w *recordingWorker) RegisterActivity(name string, act any) { w.activities[name] = act }
func (w *recordingWorker) RegisterDynamicActivity(any)           {}
func (w *recordingWorker) RegisterDynamicWorkflow(any)           {}
func (w *recordingWorker) Run(<-chan any) error                  { return nil }
func (w *recordingWorker) Start() (func(), error)                { return func() {}, nil }
func (w *recordingWorker) Stop()                                 {}
func (w *recordingWorker) TaskQueue() string                     { return "test-task-queue" }

func reconcileArgs(halls ...string) screeningOSReconcileArgs {
	return screeningOSReconcileArgs{
		OSNamePrefix: "maestro-screening-",
		ManifestURL:  testScreeningManifestURL,
		DataHalls:    halls,
	}
}

func newReconcilerEnv(fake *fakeScreeningNICo) *testsuite.TestWorkflowEnvironment {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(fake.list, activity.RegisterOptions{Name: "nico/list_operating_systems"})
	env.RegisterActivityWithOptions(fake.createOS, activity.RegisterOptions{Name: "nico/create_screening_operating_system"})
	env.RegisterActivityWithOptions(fake.readCA, activity.RegisterOptions{Name: "nico/fetch_ssh_user_ca_public_key"})
	env.RegisterActivityWithOptions(fake.fetchManifest, activity.RegisterOptions{Name: "nico/fetch_screening_image_manifest"})
	return env
}

func runReconciler(t *testing.T, fake *fakeScreeningNICo, args screeningOSReconcileArgs) error {
	t.Helper()
	env := newReconcilerEnv(fake)
	env.ExecuteWorkflow(reconcilerModule().reconcileScreeningOperatingSystems, args)
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	return env.GetWorkflowError()
}
