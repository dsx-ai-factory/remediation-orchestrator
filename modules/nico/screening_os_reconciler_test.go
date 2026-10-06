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
	"strings"
	"testing"
	"time"

	temporalclient "go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

func TestReconcileScreeningOperatingSystems(t *testing.T) {
	for name, tc := range map[string]struct {
		setup       func(f *fakeScreeningNICo)
		wantErr     string
		wantLookups int
		wantCreates int
	}{
		"already synced": {
			setup:       func(f *fakeScreeningNICo) { f.lookups["dh1"] = []lookupAnswer{osSynced()} },
			wantLookups: 1,
		},
		"created then synced": {
			setup: func(f *fakeScreeningNICo) {
				f.lookups["dh1"] = []lookupAnswer{osMissing(), osSyncing(), osSynced()}
				f.create["dh1"] = CreateScreeningOperatingSystemResult{Success: true, Created: true, OperatingSystemID: "os-1", Name: testScreeningOSName, Status: OperatingSystemStatusPending}
			},
			wantLookups: 3,
			wantCreates: 1,
		},
		"conflict reuses the winner": {
			setup: func(f *fakeScreeningNICo) {
				f.lookups["dh1"] = []lookupAnswer{osMissing(), osSynced()}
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
		"never syncs": {
			setup:       func(f *fakeScreeningNICo) { f.lookups["dh1"] = []lookupAnswer{osSyncing()} },
			wantErr:     "not synced after 1m0s",
			wantLookups: 6,
		},
		"site sync error": {
			setup:       func(f *fakeScreeningNICo) { f.lookups["dh1"] = []lookupAnswer{osErrored()} },
			wantErr:     "nothing safe to recreate",
			wantLookups: 1,
		},
		"synced site but deactivated definition": {
			setup: func(f *fakeScreeningNICo) {
				gone := osSynced()
				gone[0].Status = OperatingSystemStatusDeactivated
				f.lookups["dh1"] = []lookupAnswer{gone}
			},
			wantErr:     "nothing safe to recreate",
			wantLookups: 1,
		},
		"definition deactivated": {
			setup: func(f *fakeScreeningNICo) {
				gone := osSyncing()
				gone[0].Status = OperatingSystemStatusDeactivated
				f.lookups["dh1"] = []lookupAnswer{gone}
			},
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
		"lookup fails mid poll": {
			setup: func(f *fakeScreeningNICo) {
				f.lookups["dh1"] = []lookupAnswer{osSyncing()}
				f.failLookupAt["dh1"] = 2
			},
			wantErr:     "list operating systems",
			wantLookups: 2,
		},
		"conflict on a different image": {
			setup: func(f *fakeScreeningNICo) {
				f.lookups["dh1"] = []lookupAnswer{osMissing()}
				f.create["dh1"] = CreateScreeningOperatingSystemResult{Success: true, Created: false, Name: "maestro-screening-deadbeef"}
			},
			wantErr:     "screening_image changed while it was running",
			wantLookups: 1,
			wantCreates: 1,
		},
		"create names a different image": {
			setup: func(f *fakeScreeningNICo) {
				f.lookups["dh1"] = []lookupAnswer{osMissing()}
				f.create["dh1"] = CreateScreeningOperatingSystemResult{Success: true, Created: true, OperatingSystemID: "os-9", Name: "maestro-screening-deadbeef"}
			},
			wantErr:     "screening_image changed while it was running",
			wantLookups: 1,
			wantCreates: 1,
		},
		"definition status error": {
			setup: func(f *fakeScreeningNICo) {
				broken := osSyncing()
				broken[0].Status = OperatingSystemStatusError
				f.lookups["dh1"] = []lookupAnswer{broken}
			},
			wantErr:     "nothing safe to recreate",
			wantLookups: 1,
		},
		"disappears while syncing": {
			setup: func(f *fakeScreeningNICo) {
				f.lookups["dh1"] = []lookupAnswer{osSyncing(), osMissing()}
			},
			wantErr:     "disappeared while syncing",
			wantLookups: 2,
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
		})
	}
}

func TestReconcileScreeningOperatingSystemsHallsAreIndependent(t *testing.T) {
	fake := newFakeScreeningNICo()
	fake.lookups["dh1"] = []lookupAnswer{osErrored()}
	fake.lookups["dh2"] = []lookupAnswer{osMissing(), osSynced()}
	fake.create["dh2"] = CreateScreeningOperatingSystemResult{Success: true, Created: true, OperatingSystemID: "os-2", Name: testScreeningOSName}
	fake.lookups["dh3"] = []lookupAnswer{osSynced()}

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

func TestReconcileScreeningOperatingSystemsHallsWaitInParallel(t *testing.T) {
	fake := newFakeScreeningNICo()
	fake.lookups["dh1"] = []lookupAnswer{osSyncing()}
	fake.lookups["dh2"] = []lookupAnswer{osSyncing()}
	args := reconcileArgs("dh1", "dh2")

	env := newReconcilerEnv(fake)
	start := env.Now()
	env.ExecuteWorkflow(reconcilerModule().reconcileScreeningOperatingSystems, args)
	if err := env.GetWorkflowError(); err == nil {
		t.Fatal("workflow succeeded, want both halls to time out")
	}
	// Two halls waiting one after the other would take two timeouts.
	if elapsed := env.Now().Sub(start); elapsed >= 2*args.SyncTimeout {
		t.Fatalf("elapsed %s, halls waited sequentially", elapsed)
	}
}

func TestReconcileScreeningOperatingSystemsClipsTheLastPoll(t *testing.T) {
	fake := newFakeScreeningNICo()
	fake.lookups["dh1"] = []lookupAnswer{osSyncing()}
	args := reconcileArgs("dh1")
	args.PollInterval = 25 * time.Second

	env := newReconcilerEnv(fake)
	start := env.Now()
	env.ExecuteWorkflow(reconcilerModule().reconcileScreeningOperatingSystems, args)
	if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), "not synced after") {
		t.Fatalf("workflow error = %v, want the sync timeout", err)
	}
	// Reads at 0s, 25s and 50s, then a 10s sleep to the 60s deadline and no
	// read there: three lookups, and the run ends exactly at the timeout
	// instead of starting a read it could not finish inside the window.
	if elapsed := env.Now().Sub(start); elapsed != args.SyncTimeout {
		t.Fatalf("elapsed %s, want exactly %s", elapsed, args.SyncTimeout)
	}
	if lookups, _ := fake.calls("dh1"); lookups != 3 {
		t.Fatalf("lookups = %d, want 3", lookups)
	}
}

func TestReconcileScreeningOperatingSystemsStopsWithoutCAKey(t *testing.T) {
	fake := newFakeScreeningNICo()
	fake.caErr = nonRetryableFake("vault unreachable")
	fake.lookups["dh1"] = []lookupAnswer{osMissing()}

	err := runReconciler(t, fake, reconcileArgs("dh1"))
	if err == nil || !strings.Contains(err.Error(), "read screening ca public key") {
		t.Fatalf("workflow error = %v, want the CA read failure", err)
	}
	if lookups, creates := fake.calls("dh1"); lookups != 0 || creates != 0 {
		t.Fatalf("lookups = %d creates = %d, want no NICo calls without a CA key", lookups, creates)
	}
}

func TestReconcileScreeningOperatingSystemsRejectsBadArgs(t *testing.T) {
	for name, mutate := range map[string]func(a *screeningOSReconcileArgs){
		"no halls":              func(a *screeningOSReconcileArgs) { a.DataHalls = nil },
		"no name":               func(a *screeningOSReconcileArgs) { a.OperatingSystemName = "" },
		"zero poll interval":    func(a *screeningOSReconcileArgs) { a.PollInterval = 0 },
		"poll slower than sync": func(a *screeningOSReconcileArgs) { a.PollInterval = 2 * a.SyncTimeout },
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeScreeningNICo()
			args := reconcileArgs("dh1")
			mutate(&args)
			err := runReconciler(t, fake, args)
			if err == nil || !strings.Contains(err.Error(), "screening operating system reconciler") {
				t.Fatalf("workflow error = %v, want argument rejection", err)
			}
			if lookups, creates := fake.calls("dh1"); lookups != 0 || creates != 0 {
				t.Fatalf("lookups = %d creates = %d, want none", lookups, creates)
			}
		})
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
	wire := func(m *Module) {
		m.readScreeningCAActFn = reconcilerModule().readScreeningCAActFn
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

	t.Run("dormant until the CA activity is wired", func(t *testing.T) {
		m := newModule(t, screeningConfig())
		if m.listScreeningOSActFn == nil {
			t.Fatal("NewModule must build the reconciler's list stub")
		}
		if specs := m.ScheduleSpecs("q"); specs != nil {
			t.Fatalf("specs = %+v, want none while the CA read is unwired", specs)
		}
	})
	t.Run("dormant with the CA read wired but no list stub", func(t *testing.T) {
		m := newModule(t, screeningConfig())
		wire(m)
		m.listScreeningOSActFn = nil
		if specs := m.ScheduleSpecs("q"); specs != nil {
			t.Fatalf("specs = %+v, want none", specs)
		}
	})
	t.Run("nothing to reconcile without a screening image", func(t *testing.T) {
		m := newModule(t, validConfig())
		wire(m)
		if specs := m.ScheduleSpecs("q"); specs != nil {
			t.Fatalf("specs = %+v, want none", specs)
		}
	})
	t.Run("one schedule carrying the resolved config", func(t *testing.T) {
		cfg := screeningConfig()
		cfg.ScreeningImage.SyncTimeout = 45 * time.Minute
		cfg.ScreeningImage.ReconcileInterval = 2 * time.Hour
		m := newModule(t, cfg)
		wire(m)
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
		want := screeningOSReconcileArgs{
			OperatingSystemName: testScreeningOSName,
			DataHalls:           []screeningHall{{Cluster: "dh1", SiteID: testScreeningSiteID}, {Cluster: "dh2", SiteID: "site-2"}},
			PollInterval:        30 * time.Second,
			SyncTimeout:         45 * time.Minute,
		}
		if args.OperatingSystemName != want.OperatingSystemName || args.PollInterval != want.PollInterval || args.SyncTimeout != want.SyncTimeout || hallClusters(args.DataHalls) != hallClusters(want.DataHalls) {
			t.Fatalf("args = %+v, want %+v", args, want)
		}
		if err := args.validate(); err != nil {
			t.Fatalf("schedule args must validate: %v", err)
		}
		// The site rides along so each hall's listing is filtered to the
		// site instances boot from.
		for i, hall := range want.DataHalls {
			if args.DataHalls[i] != hall {
				t.Fatalf("halls = %+v, want %+v", args.DataHalls, want.DataHalls)
			}
		}
	})
	t.Run("hourly by default", func(t *testing.T) {
		m := newModule(t, screeningConfig())
		wire(m)
		spec, _ := scheduleArgs(t, m)
		if spec.Spec.Intervals[0].Every != time.Hour {
			t.Fatalf("interval = %s, want 1h", spec.Spec.Intervals[0].Every)
		}
	})
	t.Run("arguments follow the image", func(t *testing.T) {
		current := newModule(t, screeningConfig())
		wire(current)
		rolled := screeningConfig()
		rolled.ScreeningImage.ImageSha = strings.Repeat("a", 64)
		next := newModule(t, rolled)
		wire(next)
		currentSpec, currentArgs := scheduleArgs(t, current)
		nextSpec, nextArgs := scheduleArgs(t, next)
		if currentArgs.OperatingSystemName == nextArgs.OperatingSystemName {
			t.Fatalf("operating system name %q did not change with the image", nextArgs.OperatingSystemName)
		}
		if currentSpec.ID != nextSpec.ID {
			t.Fatalf("schedule IDs %q and %q must stay the same so the loader updates in place", currentSpec.ID, nextSpec.ID)
		}
	})
	t.Run("one connection per site", func(t *testing.T) {
		cfg := screeningConfig()
		cfg.DataHalls = append(cfg.DataHalls, DataHallConfig{Cluster: "dh1-direct", RESTBaseURL: "https://nico1b.example.com", SiteID: cfg.DataHalls[0].SiteID})
		m := newModule(t, cfg)
		wire(m)
		_, args := scheduleArgs(t, m)
		if got := hallClusters(args.DataHalls); got != "dh1,dh2" {
			t.Fatalf("halls = %q, want the first entry per site", got)
		}
	})
}

func TestSelectScreeningOperatingSystem(t *testing.T) {
	ours := func(id string, active bool) *OperatingSystem {
		return &OperatingSystem{ID: id, Name: testScreeningOSName, IsActive: active, Status: OperatingSystemStatusReady}
	}
	other := &OperatingSystem{ID: "os-9", Name: "maestro-screening-deadbeef", IsActive: true}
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
