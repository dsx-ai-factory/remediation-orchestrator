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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	temporalclient "go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func TestReconcileScreeningOperatingSystems(t *testing.T) {
	for name, tc := range map[string]struct {
		setup       func(f *fakeScreeningNICo)
		wantErr     string
		wantLookups int
		wantCreates int
	}{
		"already ready": {
			setup:       func(f *fakeScreeningNICo) { f.lookups["dh1"] = []lookupAnswer{osReady()} },
			wantLookups: 1,
		},
		"created ready": {
			setup: func(f *fakeScreeningNICo) {
				f.lookups["dh1"] = []lookupAnswer{osMissing()}
				f.create["dh1"] = CreateScreeningOperatingSystemResult{Success: true, Created: true, OperatingSystemID: "os-1", Name: testScreeningOSName, Status: OperatingSystemStatusReady, IsActive: true}
			},
			wantLookups: 1,
			wantCreates: 1,
		},
		"conflict reuses the winner": {
			setup: func(f *fakeScreeningNICo) {
				f.lookups["dh1"] = []lookupAnswer{osMissing(), osReady()}
				f.create["dh1"] = CreateScreeningOperatingSystemResult{Success: true, Created: false, Name: testScreeningOSName}
			},
			wantLookups: 2,
			wantCreates: 1,
		},
		"conflict but still missing": {
			setup: func(f *fakeScreeningNICo) {
				f.lookups["dh1"] = []lookupAnswer{osMissing()}
				f.create["dh1"] = CreateScreeningOperatingSystemResult{Success: true, Created: false, Name: testScreeningOSName}
			},
			wantErr:     "reported as existing by NICo but not listed",
			wantLookups: 2,
			wantCreates: 1,
		},
		"created but not ready": {
			setup: func(f *fakeScreeningNICo) {
				f.lookups["dh1"] = []lookupAnswer{osMissing()}
				f.create["dh1"] = CreateScreeningOperatingSystemResult{Success: true, Created: true, OperatingSystemID: "os-1", Name: testScreeningOSName, Status: OperatingSystemStatusPending, IsActive: true}
			},
			wantErr:     `has status "Pending", want Ready`,
			wantLookups: 1,
			wantCreates: 1,
		},
		"found but pending": {
			setup:       func(f *fakeScreeningNICo) { f.lookups["dh1"] = []lookupAnswer{osPending()} },
			wantErr:     `has status "Pending", want Ready`,
			wantLookups: 1,
		},
		"definition error": {
			setup:       func(f *fakeScreeningNICo) { f.lookups["dh1"] = []lookupAnswer{osErrored()} },
			wantErr:     "nothing safe to recreate",
			wantLookups: 1,
		},
		"created without a status echo reads it back": {
			setup: func(f *fakeScreeningNICo) {
				f.lookups["dh1"] = []lookupAnswer{osMissing(), osReady()}
				f.create["dh1"] = CreateScreeningOperatingSystemResult{Success: true, Created: true, OperatingSystemID: "os-1", Name: testScreeningOSName}
			},
			wantLookups: 2,
			wantCreates: 1,
		},
		"created without a status echo and then missing": {
			setup: func(f *fakeScreeningNICo) {
				f.lookups["dh1"] = []lookupAnswer{osMissing()}
				f.create["dh1"] = CreateScreeningOperatingSystemResult{Success: true, Created: true, OperatingSystemID: "os-1", Name: testScreeningOSName}
			},
			wantErr:     "created but not listed",
			wantLookups: 2,
			wantCreates: 1,
		},
		"definition deleting": {
			setup:       func(f *fakeScreeningNICo) { f.lookups["dh1"] = []lookupAnswer{osDeleting()} },
			wantErr:     "nothing safe to recreate",
			wantLookups: 1,
		},
		"conflict then errored": {
			setup: func(f *fakeScreeningNICo) {
				f.lookups["dh1"] = []lookupAnswer{osMissing(), osErrored()}
				f.create["dh1"] = CreateScreeningOperatingSystemResult{Success: true, Created: false, Name: testScreeningOSName}
			},
			wantErr:     "nothing safe to recreate",
			wantLookups: 2,
			wantCreates: 1,
		},
		"conflict on a different image": {
			setup: func(f *fakeScreeningNICo) {
				f.lookups["dh1"] = []lookupAnswer{osMissing()}
				f.create["dh1"] = CreateScreeningOperatingSystemResult{Success: true, Created: false, Name: "maestro-screening-deadbeef"}
			},
			wantErr:     "screening_image or the worker changed while it was running",
			wantLookups: 1,
			wantCreates: 1,
		},
		"create names a different image": {
			setup: func(f *fakeScreeningNICo) {
				f.lookups["dh1"] = []lookupAnswer{osMissing()}
				f.create["dh1"] = CreateScreeningOperatingSystemResult{Success: true, Created: true, OperatingSystemID: "os-9", Name: "maestro-screening-deadbeef", Status: OperatingSystemStatusReady, IsActive: true}
			},
			wantErr:     "screening_image or the worker changed while it was running",
			wantLookups: 1,
			wantCreates: 1,
		},
		"lookup fails": {
			setup:       func(f *fakeScreeningNICo) { f.lookupErr["dh1"] = nonRetryableFake("nico down") },
			wantErr:     `data hall "dh1": list operating systems`,
			wantLookups: 1,
		},
		"create fails": {
			setup: func(f *fakeScreeningNICo) {
				f.lookups["dh1"] = []lookupAnswer{osMissing()}
				f.createErr["dh1"] = nonRetryableFake("forbidden")
			},
			wantErr:     "create operating system",
			wantLookups: 1,
			wantCreates: 1,
		},
		"create neither succeeds nor conflicts": {
			setup: func(f *fakeScreeningNICo) {
				f.lookups["dh1"] = []lookupAnswer{osMissing()}
				f.create["dh1"] = CreateScreeningOperatingSystemResult{Error: "odd"}
			},
			wantErr:     "create operating system",
			wantLookups: 1,
			wantCreates: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeScreeningNICo()
			tc.setup(fake)
			err := runReconciler(t, fake, reconcileArgs("dh1"))
			if tc.wantErr == "" && err != nil {
				t.Fatalf("workflow error = %v, want success", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("workflow error = %v, want it to contain %q", err, tc.wantErr)
			}
			lookups, creates := fake.calls("dh1")
			if lookups != tc.wantLookups || creates != tc.wantCreates {
				t.Fatalf("lookups = %d creates = %d, want %d and %d", lookups, creates, tc.wantLookups, tc.wantCreates)
			}
			if fake.manifestCalls != 1 {
				t.Fatalf("manifest fetched %d times, want once per run", fake.manifestCalls)
			}
		})
	}
}

func TestReconcileScreeningOperatingSystemsHallsAreIndependent(t *testing.T) {
	fake := newFakeScreeningNICo()
	fake.lookups["dh1"] = []lookupAnswer{osErrored()}
	fake.lookups["dh2"] = []lookupAnswer{osMissing()}
	fake.create["dh2"] = CreateScreeningOperatingSystemResult{Success: true, Created: true, OperatingSystemID: "os-2", Name: testScreeningOSName, Status: OperatingSystemStatusReady, IsActive: true}
	fake.lookups["dh3"] = []lookupAnswer{osReady()}

	err := runReconciler(t, fake, reconcileArgs("dh1", "dh2", "dh3"))
	if err == nil || !strings.Contains(err.Error(), `data hall "dh1"`) {
		t.Fatalf("workflow error = %v, want dh1 named", err)
	}
	if strings.Contains(err.Error(), `"dh2"`) || strings.Contains(err.Error(), `"dh3"`) {
		t.Fatalf("workflow error = %v, healthy halls must not be reported", err)
	}
	if _, creates := fake.calls("dh2"); creates != 1 {
		t.Fatalf("dh2 creates = %d, want 1 despite dh1 failing", creates)
	}
	if lookups, creates := fake.calls("dh3"); lookups != 1 || creates != 0 {
		t.Fatalf("dh3 lookups = %d creates = %d, want 1 and 0", lookups, creates)
	}
}

func TestReconcileScreeningOperatingSystemsNamesEveryFailedHall(t *testing.T) {
	fake := newFakeScreeningNICo()
	fake.lookups["dh1"] = []lookupAnswer{osErrored()}
	fake.lookupErr["dh2"] = nonRetryableFake("nico down")

	err := runReconciler(t, fake, reconcileArgs("dh1", "dh2"))
	for _, hall := range []string{`data hall "dh1"`, `data hall "dh2"`} {
		if err == nil || !strings.Contains(err.Error(), hall) {
			t.Fatalf("workflow error = %v, want %s named", err, hall)
		}
	}
}

func TestReconcileScreeningOperatingSystemsStopsWithoutCAKey(t *testing.T) {
	fake := newFakeScreeningNICo()
	fake.caErr = nonRetryableFake("vault unreachable")
	fake.lookups["dh1"] = []lookupAnswer{osMissing()}

	err := runReconciler(t, fake, reconcileArgs("dh1"))
	if err == nil || !strings.Contains(err.Error(), "read screening ca public key") || !strings.Contains(err.Error(), "vault unreachable") {
		t.Fatalf("workflow error = %v, want the CA read failure with the activity's own message", err)
	}
	if lookups, creates := fake.calls("dh1"); lookups != 0 || creates != 0 || fake.manifestCalls != 0 {
		t.Fatalf("lookups = %d creates = %d manifests = %d, want nothing read without a CA key", lookups, creates, fake.manifestCalls)
	}
}

func TestReconcileScreeningOperatingSystemsStopsWithoutManifest(t *testing.T) {
	fake := newFakeScreeningNICo()
	fake.manifestErr = nonRetryableFake("manifest 404")
	fake.lookups["dh1"] = []lookupAnswer{osMissing()}

	err := runReconciler(t, fake, reconcileArgs("dh1"))
	if err == nil || !strings.Contains(err.Error(), "fetch screening image manifest") {
		t.Fatalf("workflow error = %v, want the manifest failure", err)
	}
	if lookups, creates := fake.calls("dh1"); lookups != 0 || creates != 0 {
		t.Fatalf("lookups = %d creates = %d, want no NICo calls without a manifest", lookups, creates)
	}
}

// The renderers run once in the workflow before any hall is touched, so a
// manifest or key that cannot render fails the run after the single manifest
// read and before any NICo call.
func TestReconcileScreeningOperatingSystemsStopsWhenRenderingFails(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate  func(f *fakeScreeningNICo)
		wantErr string
	}{
		"manifest without kernel":  {mutate: func(f *fakeScreeningNICo) { f.manifest.KernelURL = "" }, wantErr: "render screening boot script"},
		"ca key that is not a key": {mutate: func(f *fakeScreeningNICo) { f.caPublicKey = "ssh-rsa notbase64" }, wantErr: "render screening user data"},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeScreeningNICo()
			tc.mutate(fake)
			fake.lookups["dh1"] = []lookupAnswer{osMissing()}

			err := runReconciler(t, fake, reconcileArgs("dh1"))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("workflow error = %v, want %q", err, tc.wantErr)
			}
			if lookups, creates := fake.calls("dh1"); lookups != 0 || creates != 0 || fake.manifestCalls != 1 {
				t.Fatalf("lookups = %d creates = %d manifests = %d, want one manifest read and no NICo call", lookups, creates, fake.manifestCalls)
			}
		})
	}
}

// TestReconcileScreeningOperatingSystemsRefusesUnwiredCASeam covers a manual
// start on a module built without the CA seam: the run must fail with a
// message rather than panic on the nil stub.
func TestReconcileScreeningOperatingSystemsRefusesUnwiredCASeam(t *testing.T) {
	fake := newFakeScreeningNICo()
	m := reconcilerModule()
	m.fetchSSHUserCAPublicKeyActFn = nil
	env := newReconcilerEnv(fake)
	env.ExecuteWorkflow(m.reconcileScreeningOperatingSystems, reconcileArgs("dh1"))
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	err := env.GetWorkflowError()
	if err == nil || !strings.Contains(err.Error(), "not wired") {
		t.Fatalf("workflow error = %v, want the unwired seam named", err)
	}
	if lookups, creates := fake.calls("dh1"); lookups != 0 || creates != 0 || fake.manifestCalls != 0 {
		t.Fatalf("lookups = %d creates = %d manifests = %d, want nothing read", lookups, creates, fake.manifestCalls)
	}
}

func TestReconcileScreeningOperatingSystemsRejectsBadArgs(t *testing.T) {
	for name, mutate := range map[string]func(a *screeningOSReconcileArgs){
		"no halls":        func(a *screeningOSReconcileArgs) { a.DataHalls = nil },
		"no name prefix":  func(a *screeningOSReconcileArgs) { a.OSNamePrefix = "" },
		"no manifest url": func(a *screeningOSReconcileArgs) { a.ManifestURL = "" },
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeScreeningNICo()
			args := reconcileArgs("dh1")
			mutate(&args)
			err := runReconciler(t, fake, args)
			if err == nil || !strings.Contains(err.Error(), "screening operating system reconciler") {
				t.Fatalf("workflow error = %v, want argument rejection", err)
			}
			if lookups, creates := fake.calls("dh1"); lookups != 0 || creates != 0 || fake.manifestCalls != 0 {
				t.Fatalf("lookups = %d creates = %d manifests = %d, want none", lookups, creates, fake.manifestCalls)
			}
		})
	}
}

// TestScreeningManifestStubDispatchesToRegisteredActivity runs the module's
// own manifest stub against what NewModule registered on the worker. The
// registration tests only check the stub for nil, so a stub built with the
// wrong name, or one that returns nothing, is caught only here.
func TestScreeningManifestStubDispatchesToRegisteredActivity(t *testing.T) {
	w := newRecordingWorker()
	cfg := screeningConfig()
	m, err := NewModule(&cfg, w)
	if err != nil {
		t.Fatalf("NewModule: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	srv := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		_, _ = rw.Write(screeningManifestJSON(t, nil))
	}))
	t.Cleanup(srv.Close)
	m.activities.manifestClient.Transport = srv.Client().Transport

	const registered = "nico/fetch_screening_image_manifest"
	act, ok := w.activities[registered]
	if !ok {
		t.Fatalf("NewModule registered %v, want %s among them", w.names(), registered)
	}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(act, activity.RegisterOptions{Name: registered})
	env.ExecuteWorkflow(func(ctx workflow.Context) (*ScreeningImageManifest, error) {
		return m.fetchScreeningManifestActFn(ctx, fetchScreeningImageManifestArgs{ManifestURL: srv.URL + "/screening/0.3.0/manifest.json"}).Get(ctx)
	})
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("the stub did not reach the registered activity: %v", err)
	}
	var got ScreeningImageManifest
	if err := env.GetWorkflowResult(&got); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if want := testScreeningManifest(); got != *want {
		t.Fatalf("manifest = %+v, want %+v", got, *want)
	}
}

func TestScheduleSpecs(t *testing.T) {
	newModule := func(t *testing.T, cfg ModuleConfig) *Module {
		t.Helper()
		cfg.DataHalls = append(cfg.DataHalls, DataHallConfig{Cluster: "dh2", RESTBaseURL: "https://nico2.example.com", SiteID: "site-2"})
		m, err := NewModule(&cfg, worker.NewMockWorker())
		if err != nil {
			t.Fatalf("NewModule: %v", err)
		}
		t.Cleanup(func() {
			if err := m.Close(); err != nil {
				t.Errorf("Close: %v", err)
			}
		})
		return m
	}
	scheduleArgs := func(t *testing.T, m *Module) (temporalclient.ScheduleOptions, screeningOSReconcileArgs) {
		t.Helper()
		specs := m.ScheduleSpecs("test-task-queue")
		if len(specs) != 1 {
			t.Fatalf("specs = %+v, want exactly one", specs)
		}
		action, ok := specs[0].Action.(*temporalclient.ScheduleWorkflowAction)
		if !ok {
			t.Fatalf("action = %T, want *temporalclient.ScheduleWorkflowAction", specs[0].Action)
		}
		if len(action.Args) != 1 {
			t.Fatalf("action args = %+v, want one", action.Args)
		}
		args, ok := action.Args[0].(screeningOSReconcileArgs)
		if !ok {
			t.Fatalf("action arg type = %T", action.Args[0])
		}
		return specs[0], args
	}

	t.Run("NewModule wires every seam", func(t *testing.T) {
		m := newModule(t, screeningConfig())
		if m.listScreeningOSActFn == nil || m.createScreeningOSActFn == nil || m.fetchSSHUserCAPublicKeyActFn == nil || m.fetchScreeningManifestActFn == nil {
			t.Fatal("NewModule must build the list stub and register the create, CA read and manifest activities")
		}
		if specs := m.ScheduleSpecs("q"); len(specs) != 1 {
			t.Fatalf("specs = %+v, want the schedule once the ssh table and the image are configured", specs)
		}
	})
	t.Run("no schedule without the ssh table", func(t *testing.T) {
		// Validate refuses this combination, so the gate is reached only by
		// a module whose config was edited after construction; it still must
		// not hand the loader a run that can only fail on the CA read.
		m := newModule(t, screeningConfig())
		m.config.SSH = nil
		if specs := m.ScheduleSpecs("q"); specs != nil {
			t.Fatalf("specs = %+v, want none without [modules.nico.ssh]", specs)
		}
	})
	t.Run("dormant with a seam missing", func(t *testing.T) {
		for name, unwire := range map[string]func(m *Module){
			"list":     func(m *Module) { m.listScreeningOSActFn = nil },
			"create":   func(m *Module) { m.createScreeningOSActFn = nil },
			"ca read":  func(m *Module) { m.fetchSSHUserCAPublicKeyActFn = nil },
			"manifest": func(m *Module) { m.fetchScreeningManifestActFn = nil },
		} {
			m := newModule(t, screeningConfig())
			unwire(m)
			if specs := m.ScheduleSpecs("q"); specs != nil {
				t.Fatalf("%s unwired: specs = %+v, want none", name, specs)
			}
		}
	})
	t.Run("nothing to reconcile without a screening image", func(t *testing.T) {
		cfg := validConfig()
		ssh := validSSHConfig()
		cfg.SSH = &ssh
		m := newModule(t, cfg)
		if specs := m.ScheduleSpecs("q"); specs != nil {
			t.Fatalf("specs = %+v, want none", specs)
		}
	})
	t.Run("one schedule carrying the resolved config", func(t *testing.T) {
		cfg := screeningConfig()
		cfg.ScreeningImage.ReconcileInterval = 2 * time.Hour
		m := newModule(t, cfg)
		spec, args := scheduleArgs(t, m)
		action := spec.Action.(*temporalclient.ScheduleWorkflowAction)
		if spec.ID != screeningOSReconcilerScheduleID || action.ID != screeningOSReconcilerScheduleID || action.Workflow != screeningOSReconcilerWorkflowName || action.TaskQueue != "test-task-queue" {
			t.Fatalf("spec = %+v action = %+v", spec, action)
		}
		if !spec.TriggerImmediately {
			t.Fatal("the first reconcile must run on creation, not an interval later")
		}
		if len(spec.Spec.Intervals) != 1 || spec.Spec.Intervals[0].Every != 2*time.Hour {
			t.Fatalf("intervals = %+v, want one of 2h", spec.Spec.Intervals)
		}
		want := reconcileArgs("dh1", "dh2")
		if args.OSNamePrefix != want.OSNamePrefix || args.ManifestURL != want.ManifestURL || strings.Join(args.DataHalls, ",") != strings.Join(want.DataHalls, ",") {
			t.Fatalf("args = %+v, want %+v", args, want)
		}
		if err := args.validate(); err != nil {
			t.Fatalf("schedule args must validate: %v", err)
		}
	})
	t.Run("hourly by default", func(t *testing.T) {
		m := newModule(t, screeningConfig())
		spec, _ := scheduleArgs(t, m)
		if spec.Spec.Intervals[0].Every != time.Hour {
			t.Fatalf("interval = %s, want 1h", spec.Spec.Intervals[0].Every)
		}
	})
	t.Run("arguments follow the manifest", func(t *testing.T) {
		current := newModule(t, screeningConfig())
		rolled := screeningConfig()
		rolled.ScreeningImage.ManifestURL = "https://images.example.com/screening/0.4.0/manifest.json"
		next := newModule(t, rolled)
		currentSpec, currentArgs := scheduleArgs(t, current)
		nextSpec, nextArgs := scheduleArgs(t, next)
		if currentArgs.ManifestURL == nextArgs.ManifestURL {
			t.Fatalf("manifest url %q did not change with the config", nextArgs.ManifestURL)
		}
		if currentSpec.ID != nextSpec.ID {
			t.Fatalf("schedule IDs %q and %q must stay the same so the loader updates in place", currentSpec.ID, nextSpec.ID)
		}
	})
	t.Run("one connection per site", func(t *testing.T) {
		cfg := screeningConfig()
		cfg.DataHalls = append(cfg.DataHalls, DataHallConfig{Cluster: "dh1-direct", RESTBaseURL: "https://nico1b.example.com", SiteID: cfg.DataHalls[0].SiteID})
		m := newModule(t, cfg)
		_, args := scheduleArgs(t, m)
		if got := strings.Join(args.DataHalls, ","); got != "dh1,dh2" {
			t.Fatalf("halls = %q, want the first entry per site", got)
		}
	})
}

func TestSelectScreeningOperatingSystem(t *testing.T) {
	ours := func(id string, active bool) *OperatingSystem {
		return &OperatingSystem{ID: id, Name: testScreeningOSName, IsActive: active, Status: OperatingSystemStatusReady}
	}
	other := &OperatingSystem{ID: "os-9", Name: "maestro-screening-deadbeef-00000000", IsActive: true}
	for name, tc := range map[string]struct {
		systems []*OperatingSystem
		wantID  string
		wantErr bool
	}{
		"empty listing":                  {},
		"other names ignored":            {systems: []*OperatingSystem{other}},
		"active match":                   {systems: []*OperatingSystem{other, ours("os-1", true)}, wantID: "os-1"},
		"active wins over inactive":      {systems: []*OperatingSystem{ours("os-0", false), ours("os-1", true)}, wantID: "os-1"},
		"inactive returned when alone":   {systems: []*OperatingSystem{ours("os-0", false)}, wantID: "os-0"},
		"two active is an inconsistency": {systems: []*OperatingSystem{ours("os-1", true), ours("os-2", true)}, wantErr: true},
		"nil row skipped":                {systems: []*OperatingSystem{nil, ours("os-1", true)}, wantID: "os-1"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := selectScreeningOperatingSystem(tc.systems, testScreeningOSName)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("got %+v, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if (got == nil) != (tc.wantID == "") || (got != nil && got.ID != tc.wantID) {
				t.Fatalf("got %+v, want id %q", got, tc.wantID)
			}
		})
	}
}

// TestReconcileScreeningOperatingSystemsRefusesInactiveDefinition covers the
// IsActive half of the usability check in both places a definition reaches
// it: a listing row and a create echo. A Ready status alone is not enough.
func TestReconcileScreeningOperatingSystemsRefusesInactiveDefinition(t *testing.T) {
	for name, tc := range map[string]struct {
		setup       func(f *fakeScreeningNICo)
		wantCreates int
	}{
		"deactivated in the listing": {setup: func(f *fakeScreeningNICo) {
			gone := osReady()
			gone[0].IsActive = false
			gone[0].Status = OperatingSystemStatusDeactivated
			f.lookups["dh1"] = []lookupAnswer{gone}
		}},
		"ready but inactive in the listing": {setup: func(f *fakeScreeningNICo) {
			idle := osReady()
			idle[0].IsActive = false
			f.lookups["dh1"] = []lookupAnswer{idle}
		}},
		"ready but inactive in the create echo": {setup: func(f *fakeScreeningNICo) {
			f.lookups["dh1"] = []lookupAnswer{osMissing()}
			f.create["dh1"] = CreateScreeningOperatingSystemResult{Success: true, Created: true, OperatingSystemID: "os-1", Name: testScreeningOSName, Status: OperatingSystemStatusReady}
		}, wantCreates: 1},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeScreeningNICo()
			tc.setup(fake)

			err := runReconciler(t, fake, reconcileArgs("dh1"))
			if err == nil || !strings.Contains(err.Error(), "is inactive") {
				t.Fatalf("workflow error = %v, want the inactive definition named", err)
			}
			if _, creates := fake.calls("dh1"); creates != tc.wantCreates {
				t.Fatalf("creates = %d, want %d: the name is still taken", creates, tc.wantCreates)
			}
		})
	}
}
