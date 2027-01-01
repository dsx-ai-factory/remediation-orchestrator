// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	temporalworker "go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

func TestAggregateMaterializedViewDeclarations(t *testing.T) {
	t.Parallel()

	configA := core.MaterializedViewManagerConfig{
		Name:            "a_view",
		RefreshInterval: 10 * time.Minute,
		HasUniqueIndex:  true,
	}
	configB := core.MaterializedViewManagerConfig{
		Name:            "b_view",
		RefreshInterval: 5 * time.Minute,
		HasUniqueIndex:  false,
	}
	declarations := []materializedViewDeclaration{
		{
			TenantUUID: "22222222-2222-2222-2222-222222222222",
			TenantID:   "tenant-b",
			ModuleName: "module-b",
			Config:     configB,
		},
		{
			TenantUUID: "11111111-1111-1111-1111-111111111111",
			TenantID:   "tenant-a",
			ModuleName: "module-a",
			Config:     configA,
		},
		{
			TenantUUID: "22222222-2222-2222-2222-222222222222",
			TenantID:   "tenant-b",
			ModuleName: "module-a",
			Config:     configA,
		},
	}

	configs, desiredCount, errs := aggregateMaterializedViewDeclarations(declarations)
	if len(errs) != 0 {
		t.Fatalf("aggregateMaterializedViewDeclarations() errors = %v, want none", errs)
	}
	if desiredCount != 2 {
		t.Fatalf("desired count = %d, want 2", desiredCount)
	}
	if want := []core.MaterializedViewManagerConfig{configA, configB}; !reflect.DeepEqual(configs, want) {
		t.Fatalf("configs = %#v, want %#v", configs, want)
	}
}

func TestAggregateMaterializedViewDeclarationsRejectsConflicts(t *testing.T) {
	t.Parallel()

	declarations := []materializedViewDeclaration{
		{
			TenantUUID: "11111111-1111-1111-1111-111111111111",
			TenantID:   "tenant-a",
			ModuleName: "module-a",
			Config: core.MaterializedViewManagerConfig{
				Name:            "independent_view",
				RefreshInterval: 10 * time.Minute,
				HasUniqueIndex:  true,
			},
		},
		{
			TenantUUID: "22222222-2222-2222-2222-222222222222",
			TenantID:   "tenant-b",
			ModuleName: "module-b",
			Config: core.MaterializedViewManagerConfig{
				Name:            "shared_view",
				RefreshInterval: 5 * time.Minute,
				HasUniqueIndex:  false,
			},
		},
		{
			TenantUUID: "11111111-1111-1111-1111-111111111111",
			TenantID:   "tenant-a",
			ModuleName: "module-a",
			Config: core.MaterializedViewManagerConfig{
				Name:            "shared_view",
				RefreshInterval: 10 * time.Minute,
				HasUniqueIndex:  true,
			},
		},
	}

	configs, desiredCount, errs := aggregateMaterializedViewDeclarations(declarations)
	wantConfigs := []core.MaterializedViewManagerConfig{{
		Name:            "independent_view",
		RefreshInterval: 10 * time.Minute,
		HasUniqueIndex:  true,
	}}
	if !reflect.DeepEqual(configs, wantConfigs) {
		t.Fatalf("configs = %#v, want %#v", configs, wantConfigs)
	}
	if desiredCount != 2 {
		t.Fatalf("desired count = %d, want 2", desiredCount)
	}
	if len(errs) != 1 {
		t.Fatalf("errors = %v, want one conflict", errs)
	}
	for _, want := range []string{
		`materialized view "shared_view" has conflicting declarations`,
		"tenant tenant-a (11111111-1111-1111-1111-111111111111), module module-a",
		"tenant tenant-b (22222222-2222-2222-2222-222222222222), module module-b",
	} {
		if !strings.Contains(errs[0], want) {
			t.Fatalf("conflict = %q, want substring %q", errs[0], want)
		}
	}
}

func TestSyncMaterializedViewSchedulesRequiresManagerForDeclarations(t *testing.T) {
	t.Parallel()

	activities := &moduleScheduleSyncActivities{}
	result, err := activities.syncMaterializedViewSchedules(
		t.Context(),
		syncMaterializedViewSchedulesArgs{},
	)
	if err != nil {
		t.Fatalf("empty sync error = %v", err)
	}
	if len(result.Errors) != 0 {
		t.Fatalf("empty sync errors = %v, want none", result.Errors)
	}

	_, err = activities.syncMaterializedViewSchedules(
		t.Context(),
		syncMaterializedViewSchedulesArgs{
			Configs: []core.MaterializedViewManagerConfig{{
				Name:            "test_view",
				RefreshInterval: time.Minute,
			}},
		},
	)
	if err == nil || !strings.Contains(err.Error(), "materialized view manager is not configured") {
		t.Fatalf("sync error = %v, want missing manager error", err)
	}
}

func TestSyncMaterializedViewSchedulesReturnsPerViewErrors(t *testing.T) {
	t.Parallel()

	activities := &moduleScheduleSyncActivities{
		materializedViewManager: &core.MaterializedViewManager{},
	}
	result, err := activities.syncMaterializedViewSchedules(
		t.Context(),
		syncMaterializedViewSchedulesArgs{
			Configs: []core.MaterializedViewManagerConfig{{
				Name: "invalid_view",
			}},
		},
	)
	if err != nil {
		t.Fatalf("syncMaterializedViewSchedules() error = %v", err)
	}
	if len(result.Errors) != 1 ||
		!strings.Contains(result.Errors[0], `materialized view "invalid_view"`) ||
		!strings.Contains(result.Errors[0], "refresh interval must be positive") {
		t.Fatalf("errors = %v, want invalid refresh interval for invalid_view", result.Errors)
	}
}

func newSyncModuleSchedulesTestEnv(
	t *testing.T,
	tenants []moduleScheduleTenantInfo,
	childWorkflow func(workflow.Context, updateModuleSchedulesArgs) (*updateModuleSchedulesResult, error),
	syncMaterializedViewSchedules func(
		context.Context,
		syncMaterializedViewSchedulesArgs,
	) (*syncMaterializedViewSchedulesResult, error),
) (*testsuite.TestWorkflowEnvironment, *ModuleScheduleSyncWorkflow) {
	t.Helper()

	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()
	env.SetContextPropagators([]workflow.ContextPropagator{identity.NewPropagator()})
	// syncModuleSchedules fans out to multiple child workflows; under CI load the
	// test harness can take longer than Temporal's default 1s deadlock detector.
	env.SetWorkerOptions(temporalworker.Options{DeadlockDetectionTimeout: 10 * time.Second})
	listScheduleTenants := func(context.Context, listScheduleTenantsArgs) (*listScheduleTenantsResult, error) {
		return &listScheduleTenantsResult{
			Tenants: tenants,
		}, nil
	}

	env.RegisterActivityWithOptions(listScheduleTenants, activity.RegisterOptions{Name: "moduleloader/list_active_tenants"})
	env.RegisterActivityWithOptions(
		syncMaterializedViewSchedules,
		activity.RegisterOptions{Name: "moduleloader/sync_materialized_view_schedules"},
	)
	env.RegisterWorkflowWithOptions(childWorkflow, workflow.RegisterOptions{Name: syncTenantModuleSchedulesWorkflowName})

	msw := &ModuleScheduleSyncWorkflow{
		tenantWorkflowExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti),
		listScheduleTenantsFn: temporalutil.NewExecuteActivityFunc(
			"moduleloader",
			"list_active_tenants",
			listScheduleTenants,
			temporalutil.DefaultFastTimeout,
		),
		syncMaterializedViewSchedulesFn: temporalutil.NewExecuteActivityFunc(
			"moduleloader",
			"sync_materialized_view_schedules",
			syncMaterializedViewSchedules,
			temporalutil.DefaultSlowTimeout,
		),
	}

	return env, msw
}

func TestSyncModuleSchedulesAggregatesMaterializedViewDeclarations(t *testing.T) {
	configA := core.MaterializedViewManagerConfig{
		Name:            "a_view",
		RefreshInterval: 10 * time.Minute,
		HasUniqueIndex:  true,
	}
	configB := core.MaterializedViewManagerConfig{
		Name:            "b_view",
		RefreshInterval: 5 * time.Minute,
	}
	childWorkflow := func(_ workflow.Context, args updateModuleSchedulesArgs) (*updateModuleSchedulesResult, error) {
		configs := []core.MaterializedViewManagerConfig{configA}
		if args.TenantID == "tenant-b" {
			configs = append(configs, configB)
		}
		declarations := make([]materializedViewDeclaration, 0, len(configs))
		for _, config := range configs {
			declarations = append(declarations, materializedViewDeclaration{
				TenantUUID: args.TenantUUID,
				TenantID:   args.TenantID,
				ModuleName: "test-module",
				Config:     config,
			})
		}
		return &updateModuleSchedulesResult{
			MaterializedViewDeclarations: declarations,
		}, nil
	}

	var gotConfigs []core.MaterializedViewManagerConfig
	syncMaterializedViewSchedules := func(
		_ context.Context,
		args syncMaterializedViewSchedulesArgs,
	) (*syncMaterializedViewSchedulesResult, error) {
		gotConfigs = args.Configs
		return &syncMaterializedViewSchedulesResult{
			Errors: []string{"b_view update failed"},
		}, nil
	}
	env, msw := newSyncModuleSchedulesTestEnv(
		t,
		[]moduleScheduleTenantInfo{
			{UUID: tenant.DefaultTenantUUID.String(), ID: tenant.DefaultTenantID},
			{UUID: "22222222-2222-2222-2222-222222222222", ID: "tenant-b"},
		},
		childWorkflow,
		syncMaterializedViewSchedules,
	)

	env.ExecuteWorkflow(msw.syncModuleSchedules)

	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error = %v", err)
	}
	if want := []core.MaterializedViewManagerConfig{configA, configB}; !reflect.DeepEqual(gotConfigs, want) {
		t.Fatalf("synced configs = %#v, want %#v", gotConfigs, want)
	}
	var result SyncModuleSchedulesResults
	if err := env.GetWorkflowResult(&result); err != nil {
		t.Fatalf("GetWorkflowResult() error = %v", err)
	}
	if result.NumMaterializedViewSchedules != 2 {
		t.Fatalf("NumMaterializedViewSchedules = %d, want 2", result.NumMaterializedViewSchedules)
	}
	if want := []string{"b_view update failed"}; !reflect.DeepEqual(result.Errors, want) {
		t.Fatalf("Errors = %v, want %v", result.Errors, want)
	}
}

func TestSyncModuleSchedulesLegacyVersionOmitsMaterializedViewActivity(t *testing.T) {
	childWorkflow := func(_ workflow.Context, args updateModuleSchedulesArgs) (*updateModuleSchedulesResult, error) {
		return &updateModuleSchedulesResult{
			MaterializedViewDeclarations: []materializedViewDeclaration{{
				TenantUUID: args.TenantUUID,
				TenantID:   args.TenantID,
				ModuleName: "test-module",
				Config: core.MaterializedViewManagerConfig{
					Name:            "test_view",
					RefreshInterval: 10 * time.Minute,
				},
			}},
		}, nil
	}
	syncCalled := false
	syncMaterializedViewSchedules := func(
		context.Context,
		syncMaterializedViewSchedulesArgs,
	) (*syncMaterializedViewSchedulesResult, error) {
		syncCalled = true
		return nil, errors.New("must not be called")
	}
	env, msw := newSyncModuleSchedulesTestEnv(
		t,
		[]moduleScheduleTenantInfo{{
			UUID: tenant.DefaultTenantUUID.String(),
			ID:   tenant.DefaultTenantID,
		}},
		childWorkflow,
		syncMaterializedViewSchedules,
	)
	env.OnGetVersion(
		syncMaterializedViewSchedulesVersion,
		workflow.DefaultVersion,
		workflow.Version(1),
	).Return(workflow.DefaultVersion)

	env.ExecuteWorkflow(msw.syncModuleSchedules)

	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error = %v", err)
	}
	if syncCalled {
		t.Fatal("materialized view activity ran for the legacy workflow version")
	}
	var result SyncModuleSchedulesResults
	if err := env.GetWorkflowResult(&result); err != nil {
		t.Fatalf("GetWorkflowResult() error = %v", err)
	}
	if result.NumMaterializedViewSchedules != 0 {
		t.Fatalf("NumMaterializedViewSchedules = %d, want 0", result.NumMaterializedViewSchedules)
	}
}

func TestMaterializedViewScheduleResultJSONCompatibility(t *testing.T) {
	t.Parallel()

	childJSON, err := json.Marshal(updateModuleSchedulesResult{})
	if err != nil {
		t.Fatalf("json.Marshal(child result) error = %v", err)
	}
	if strings.Contains(string(childJSON), "materialized_view_declarations") {
		t.Fatalf("legacy child result JSON includes new field: %s", childJSON)
	}

	parentJSON, err := json.Marshal(SyncModuleSchedulesResults{})
	if err != nil {
		t.Fatalf("json.Marshal(parent result) error = %v", err)
	}
	if strings.Contains(string(parentJSON), "num_materialized_view_schedules") {
		t.Fatalf("legacy parent result JSON includes new field: %s", parentJSON)
	}
}
