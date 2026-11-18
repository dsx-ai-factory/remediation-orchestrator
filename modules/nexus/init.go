// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexus

import (
	"context"
	"encoding/json"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/nexusidentity"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexusdiscovery"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexuslifecycle"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/interceptor"
)

// ModuleConfig is decoded by the ordinary module configuration parser.
type ModuleConfig = nexuslifecycle.TenantConfig

type lookupResult struct {
	Allowed bool
	nexusdiscovery.LookupResult
}

type moduleDependencies struct{ infra modules.Infra }

func init() {
	worker.RegisterModuleInterceptor(func() interceptor.WorkerInterceptor { return nexusidentity.NewInterceptor() })
	modules.RegisterConstruct("nexus", func(cfg *ModuleConfig, _ *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		m := newModule(w, *cfg)
		if !infra.MetadataOnly && infra.Pool != nil {
			m.dependencies = &moduleDependencies{infra: infra}
		}
		m.lookup = temporalutil.RegisterActivity(w, "nexus", "lookup", func(ctx context.Context, in nexusdiscovery.LookupRequest) (*lookupResult, error) {
			out := &lookupResult{Allowed: cfg.Allows(nexuslifecycle.Service{Endpoint: in.Endpoint, Name: in.Service})}
			if !out.Allowed {
				return out, nil
			}
			observed, err := queryDiscovery(ctx, activity.GetClient(ctx), discoveryQuery{Service: nexuslifecycle.Service{Endpoint: in.Endpoint, Name: in.Service}})
			if err != nil {
				return nil, err
			}
			out.LookupResult = observed.Result
			return out, nil
		}, temporalutil.Timeout{StartToClose: 5 * time.Second, ScheduleToClose: 10 * time.Second})
		nexuslifecycle.Register(w, nexuslifecycle.Store{Pool: infra.Pool})
		return m, nil
	})
	modules.RegisterModuleDescriptor("nexus", modules.ModuleRegistration{
		GlobalPersistentWorkflows: []temporalutil.PersistentWorkflowSpec{{RegisterOnly: true, WorkflowID: DiscoveryWorkflowID, WorkflowName: DiscoveryWorkflowID, Workflow: discoveryWorkflow}},
		ParseConfig: func(raw json.RawMessage) (modules.ModuleConfig, error) {
			var cfg ModuleConfig
			if err := json.Unmarshal(raw, &cfg); err != nil {
				return nil, err
			}
			return &cfg, cfg.Validate()
		},
	})
}

// RegisterAuthorizedRoutes exposes Nexus administration through ordinary module routes.
func (m *Module) RegisterAuthorizedRoutes(mux *authz.AuthorizedMux) {
	if m.dependencies == nil {
		return
	}
	infra := m.dependencies.infra
	(&discoveryAdmin{logger: infra.Logger}).RegisterRoutes(mux)
	nexuslifecycle.NewServer(infra.Logger, nexuslifecycle.Store{Pool: infra.Pool}).RegisterRoutes(mux)
}

// PersistentWorkflowSpecs declares discovery startup and registration for live
// module loading. Returning this declaration performs no I/O; constructors and
// metadata/replay builds remain passive.
func (m *Module) PersistentWorkflowSpecs() []temporalutil.PersistentWorkflowSpec {
	if m.dependencies == nil {
		return nil
	}
	return []temporalutil.PersistentWorkflowSpec{{
		StartOnDynamicLoad:   true,
		WorkflowID:           DiscoveryWorkflowID,
		WorkflowName:         DiscoveryWorkflowID,
		StartArgs:            []any{discoveryState{InitialServices: m.policy.Services}},
		AlreadyStartedSignal: &temporalutil.PersistentWorkflowSignal{Name: discoveryRegister, Arg: m.policy.Services},
	}}
}
