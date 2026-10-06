// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptworkflow

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

// TestGetDynamicConfig_ForwardsConfigRef guards the worker-side half of the
// onboarding smoke-test pin: the activity must pass the pinned ConfigRef
// through to the fetcher so the runtime is built from the draft config rather
// than the tenant's active config. A regression here would leave the
// dispatch-time test green while execution silently fell back to active config.
func TestGetDynamicConfig_ForwardsConfigRef(t *testing.T) {
	var gotTenantID string
	var gotRef tenant.ConfigRef
	swa := &scriptWorkflowActivities{
		dynamicConfigFetcher: func(_ context.Context, tenantID string, ref tenant.ConfigRef) (string, error) {
			gotTenantID = tenantID
			gotRef = ref
			return "[modules.ssh]\n", nil
		},
	}

	wantRef := tenant.ConfigRef{ConfigID: 31, ConfigSHA: "abc123"}
	res, err := swa.getDynamicConfig(context.Background(), getDynamicConfigArgs{TenantID: "tenant-x", ConfigRef: wantRef})
	if err != nil {
		t.Fatalf("getDynamicConfig() error = %v", err)
	}
	if gotTenantID != "tenant-x" {
		t.Errorf("fetcher tenantID = %q, want tenant-x", gotTenantID)
	}
	if gotRef != wantRef {
		t.Errorf("fetcher ConfigRef = %+v, want %+v (pinned ref must reach the worker fetch)", gotRef, wantRef)
	}
	if res.ConfigTOML != "[modules.ssh]\n" {
		t.Errorf("ConfigTOML = %q, want the fetched draft config", res.ConfigTOML)
	}
}

func TestResolveRuntime(t *testing.T) {
	for _, tc := range []struct {
		name      string
		tenantID  string
		static    bool
		fetchFail bool
		buildFail bool
		wantBuild bool
		wantError string
	}{
		{name: "tenant", tenantID: "tenant-a", wantBuild: true},
		{name: "default name", tenantID: tenant.DefaultTenantID},
		{name: "default UUID", tenantID: tenant.DefaultTenantUUID.String()},
		{name: "no tenant"},
		{name: "static", tenantID: "tenant-a", static: true},
		{name: "fetch failure", tenantID: "tenant-a", fetchFail: true, wantError: "failed to get dynamic config"},
		{name: "build failure", tenantID: "tenant-a", buildFail: true, wantBuild: true, wantError: "failed to build tenant runtime"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			base := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules())
			dynamic := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules())
			ref := tenant.ConfigRef{ConfigID: 7, ConfigSHA: "test-config-sha"}
			built := false
			fetched := false
			wr := &WorkflowRunner{Runtime: base}
			if !tc.static {
				fetch := func(_ context.Context, args getDynamicConfigArgs) (*getDynamicConfigResult, error) {
					fetched = true
					wantTenant := tc.tenantID
					if wantTenant == "" {
						wantTenant = tenant.DefaultTenantID
					}
					if args.TenantID != wantTenant || args.ConfigRef != ref {
						return nil, temporal.NewNonRetryableApplicationError("wrong tenant or config ref", "test", nil)
					}
					if tc.fetchFail {
						return nil, temporal.NewNonRetryableApplicationError("config unavailable", "test", nil)
					}
					return &getDynamicConfigResult{ConfigTOML: "tenant config"}, nil
				}
				env.RegisterActivityWithOptions(fetch, activity.RegisterOptions{Name: "scriptserver/get_dynamic_config"})
				wr.getDynamicConfigFn = temporalutil.NewExecuteActivityFunc("scriptserver", "get_dynamic_config", fetch, temporalutil.DefaultFastTimeout)
				wr.runtimeBuilder = func(config string) (*scriptrt.Runtime, error) {
					built = true
					if tc.buildFail || config != "tenant config" {
						return nil, fmt.Errorf("cannot build runtime from %q", config)
					}
					return dynamic, nil
				}
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				ctx = tenantcontext.WithTenantUUID(ctx, tc.tenantID)
				ctx, rt, err := wr.ResolveRuntime(ctx, ref)
				if err != nil {
					return err
				}
				wantRuntime := base
				if tc.wantBuild {
					wantRuntime = dynamic
				}
				if rt != wantRuntime {
					return fmt.Errorf("wrong runtime selected")
				}
				if !tc.static {
					info, ok := tenant.WorkflowTenantInfoFromContext(ctx)
					if !ok || info.ConfigRef != ref || info.ConfigTOML != "tenant config" {
						return fmt.Errorf("tenant configuration missing from workflow context")
					}
				}
				return nil
			})
			err := env.GetWorkflowError()
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("error = %v, want %q", err, tc.wantError)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if built != tc.wantBuild || fetched == tc.static {
				t.Errorf("built = %v, fetched = %v; want built = %v, fetched = %v", built, fetched, tc.wantBuild, !tc.static)
			}
		})
	}
}
