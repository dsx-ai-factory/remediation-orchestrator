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
	"strings"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
)

const testScreeningOSName = "maestro-screening-3fa85f64"

// lookupAnswer is what one listing returns: the definitions of the hall's
// site. The fixtures below are functions so a test can mutate a row without
// touching the next test's copy.
type lookupAnswer []*OperatingSystem

func osMissing() lookupAnswer { return lookupAnswer{} }

func osSyncing() lookupAnswer {
	return lookupAnswer{{ID: "os-1", Name: testScreeningOSName, IsActive: true, Status: OperatingSystemStatusSyncing, SiteSyncStatus: OperatingSystemSiteStatusSyncing}}
}

func osSynced() lookupAnswer {
	return lookupAnswer{{ID: "os-1", Name: testScreeningOSName, IsActive: true, Status: OperatingSystemStatusReady, SiteSyncStatus: OperatingSystemSiteStatusSynced}}
}

func osErrored() lookupAnswer {
	return lookupAnswer{{ID: "os-1", Name: testScreeningOSName, IsActive: true, Status: OperatingSystemStatusReady, SiteSyncStatus: OperatingSystemSiteStatusError}}
}

// fakeScreeningNICo stands in for the three activities the reconciler calls.
// Each hall has a scripted sequence of listing answers; the last one repeats,
// so a hall that never syncs keeps answering Syncing until the deadline.
type fakeScreeningNICo struct {
	mu        sync.Mutex
	lookups   map[string][]lookupAnswer
	lookupErr map[string]error
	// failLookupAt fails the n-th listing (1-based) of a hall, so a NICo that
	// drops out in the middle of a poll can be scripted.
	failLookupAt map[string]int
	create       map[string]CreateScreeningOperatingSystemResult
	createErr    map[string]error
	caPublicKey  string
	caErr        error
	lookupCalls  map[string]int
	createCalls  map[string]int
}

func newFakeScreeningNICo() *fakeScreeningNICo {
	return &fakeScreeningNICo{
		lookups:      map[string][]lookupAnswer{},
		lookupErr:    map[string]error{},
		failLookupAt: map[string]int{},
		create:       map[string]CreateScreeningOperatingSystemResult{},
		createErr:    map[string]error{},
		caPublicKey:  testScreeningCAKey,
		lookupCalls:  map[string]int{},
		createCalls:  map[string]int{},
	}
}

// list is the module's list_operating_systems activity as the reconciler
// sees it. The site filter is part of the contract: without it NICo would
// report another site's sync status, so a listing without it fails here.
func (f *fakeScreeningNICo) list(_ context.Context, args ListOperatingSystemsArgs) (*ListOperatingSystemsResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if args.SiteID != testScreeningSiteID {
		return nil, temporal.NewNonRetryableApplicationError("listing without the hall's site filter: "+args.SiteID, nicoAPIErrorType, nil)
	}
	call := f.lookupCalls[args.DataHall]
	f.lookupCalls[args.DataHall]++
	if err := f.lookupErr[args.DataHall]; err != nil {
		return nil, err
	}
	if at := f.failLookupAt[args.DataHall]; at != 0 && call+1 == at {
		return nil, nonRetryableFake("nico dropped out mid poll")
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
	if args.CAPublicKey != testScreeningCAKey {
		return nil, temporal.NewNonRetryableApplicationError("create received the wrong CA key", nicoAPIErrorType, nil)
	}
	if err := f.createErr[args.DataHall]; err != nil {
		return nil, err
	}
	result := f.create[args.DataHall]
	return &result, nil
}

func (f *fakeScreeningNICo) readCA(context.Context, readScreeningCAPublicKeyArgs) (*readScreeningCAPublicKeyResult, error) {
	if f.caErr != nil {
		return nil, f.caErr
	}
	return &readScreeningCAPublicKeyResult{PublicKey: f.caPublicKey}, nil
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
		createScreeningOSActFn: temporalutil.NewExecuteActivityFunc[CreateScreeningOperatingSystemArgs, CreateScreeningOperatingSystemResult]("nico", "create_screening_operating_system", nil, temporalutil.DefaultFastTimeout),
		listScreeningOSActFn:   temporalutil.NewExecuteActivityFunc[ListOperatingSystemsArgs, ListOperatingSystemsResult]("nico", "list_operating_systems", nil, screeningListTimeout),
		readScreeningCAActFn:   temporalutil.NewExecuteActivityFunc[readScreeningCAPublicKeyArgs, readScreeningCAPublicKeyResult]("nico", "read_screening_ca_public_key", nil, temporalutil.DefaultFastTimeout),
	}
}

func reconcileArgs(halls ...string) screeningOSReconcileArgs {
	args := screeningOSReconcileArgs{
		OperatingSystemName: testScreeningOSName,
		PollInterval:        10 * time.Second,
		SyncTimeout:         time.Minute,
	}
	for _, hall := range halls {
		args.DataHalls = append(args.DataHalls, screeningHall{Cluster: hall, SiteID: testScreeningSiteID})
	}
	return args
}

// hallClusters renders the halls of a schedule argument for assertions.
func hallClusters(halls []screeningHall) string {
	clusters := make([]string, len(halls))
	for i, hall := range halls {
		clusters[i] = hall.Cluster
	}
	return strings.Join(clusters, ",")
}

func newReconcilerEnv(fake *fakeScreeningNICo) *testsuite.TestWorkflowEnvironment {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(fake.list, activity.RegisterOptions{Name: "nico/list_operating_systems"})
	env.RegisterActivityWithOptions(fake.createOS, activity.RegisterOptions{Name: "nico/create_screening_operating_system"})
	env.RegisterActivityWithOptions(fake.readCA, activity.RegisterOptions{Name: "nico/read_screening_ca_public_key"})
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
