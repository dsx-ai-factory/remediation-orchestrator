// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexus

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexusdiscovery"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"go.temporal.io/sdk/activity"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexuslifecycle"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestTenantAllowlistRejectsUnavailableServicesBeforeExternalWork(t *testing.T) {
	for _, cfg := range []ModuleConfig{{}, {Services: []nexuslifecycle.Service{{Endpoint: testEndpoint, Name: "another"}}}} {
		env := newEnv(t)
		m := *testModule
		m.policy = &cfg
		env.ExecuteWorkflow(func(ctx workflow.Context) error {
			ctx = tenantcontext.WithTenantUUID(ctx, testTenantUUID)
			_, err := m.call(ctx, validArgs())
			if err == nil || !strings.Contains(err.Error(), "not enabled for this tenant") {
				return fmt.Errorf("allowlist error=%v", err)
			}
			return nil
		})
		if err := env.GetWorkflowError(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAllowlistDecisionCachedPerServiceAndRun(t *testing.T) {
	for _, allowed := range []bool{true, false} {
		t.Run(fmt.Sprintf("allowed=%t", allowed), func(t *testing.T) {
			env := newEnv(t)
			// Three distinct endpoint/service pairs and a fresh run must each
			// record a policy decision; every lookup still reads discovery.
			calls := 0
			env.RegisterActivityWithOptions(func(context.Context, nexusdiscovery.LookupRequest) (*lookupResult, error) {
				calls++
				return &lookupResult{Allowed: allowed == (calls%3 == 1)}, nil
			}, activity.RegisterOptions{Name: nexusdiscovery.LookupActivity})
			m := *testModule
			m.policy = &ModuleConfig{}
			m.lookup = temporalutil.NewExecuteActivityFunc("nexus", "lookup", func(context.Context, nexusdiscovery.LookupRequest) (*lookupResult, error) { return nil, nil }, temporalutil.DefaultFastTimeout)
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				st := &runState{}
				services := []nexuslifecycle.Service{
					{Endpoint: testEndpoint, Name: testService},
					{Endpoint: testEndpoint, Name: "another"},
					{Endpoint: "another", Name: testService},
				}
				for _, svc := range services {
					for range 3 {
						got, err := m.lookupService(ctx, st, svc)
						if err != nil || got.Allowed != allowed {
							return fmt.Errorf("service %v allowed=%t, err=%v; want %t", svc, got.Allowed, err, allowed)
						}
					}
				}
				got, err := m.lookupService(ctx, &runState{}, services[0])
				if err != nil || got.Allowed != allowed {
					return fmt.Errorf("new run allowed=%t, err=%v; want %t", got.Allowed, err, allowed)
				}
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if calls != 10 {
				t.Fatalf("lookup calls=%d, want a fresh observation for every lookup", calls)
			}
		})
	}
}

func TestAllowlistDecodeFailureDoesNotCacheDecision(t *testing.T) {
	env := newEnv(t)
	env.OnSideEffect().Return("invalid boolean").Once()
	env.OnSideEffect().Return(true).Once()
	m := *testModule
	m.policy = &ModuleConfig{}
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		st := &runState{}
		svc := nexuslifecycle.Service{Endpoint: testEndpoint, Name: testService}
		if _, err := m.lookupService(ctx, st, svc); err == nil {
			return fmt.Errorf("expected allowlist decoding error")
		}
		for range 2 {
			allowed, err := m.lookupService(ctx, st, svc)
			if err != nil || !allowed.Allowed {
				return fmt.Errorf("allowed=%t, err=%v after decoding failure", allowed.Allowed, err)
			}
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	env.AssertExpectations(t)
}
