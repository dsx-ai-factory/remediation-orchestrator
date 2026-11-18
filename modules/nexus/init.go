// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexus

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/nexusidentity"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexusdiscovery"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexuslifecycle"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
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
			tc, info := activity.GetClient(ctx), activity.GetInfo(ctx)
			observed, err := queryDiscovery(ctx, tc, discoveryQuery{Service: nexuslifecycle.Service{Endpoint: in.Endpoint, Name: in.Service}})
			var missing *serviceerror.NotFound
			if errors.As(err, &missing) || (err == nil && !observed.Registered) {
				if err = m.activate(ctx, tc, info.TaskQueue, info.WorkflowNamespace); err == nil {
					observed, err = queryDiscovery(ctx, tc, discoveryQuery{Service: nexuslifecycle.Service{Endpoint: in.Endpoint, Name: in.Service}})
				}
			}
			if err != nil {
				return nil, err
			}
			startReconciliation(infra.Pool, tc, info.WorkflowNamespace, infra.Logger)
			out.LookupResult = observed.Result
			return out, nil
		}, temporalutil.Timeout{StartToClose: 5 * time.Second, ScheduleToClose: 10 * time.Second})
		w.RegisterActivity(nexuslifecycle.AcquireActivity, func(ctx context.Context, in nexuslifecycle.AcquireArgs) (*nexuslifecycle.AcquireResult, error) {
			return nexuslifecycle.Acquire(ctx, nexuslifecycle.Store{Pool: infra.Pool}, in)
		})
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
	inner := http.NewServeMux()
	authorized := authz.NewAuthorizedMux(router.WithRouteTags(inner), mux.Authorizer())
	(&discoveryAdmin{logger: infra.Logger}).RegisterRoutes(authorized)
	nexuslifecycle.NewServer(infra.Logger, nexuslifecycle.Store{Pool: infra.Pool}).RegisterRoutes(authorized)
	mux.HandleFunc("/api/v1/nexus/", rbac.ScopeSiteAdmin, func(w http.ResponseWriter, r *http.Request) {
		if runtime, ok := temporalutil.WorkflowDispatchContextFromContext(r.Context()); ok {
			if err := m.activate(r.Context(), runtime.Client, runtime.TaskQueue, runtime.Namespace); err != nil {
				http.Error(w, "Nexus discovery is unavailable", http.StatusServiceUnavailable)
				return
			}
		}
		inner.ServeHTTP(w, r)
	})
	if infra.Core != nil && infra.Core.Client != nil {
		if err := m.activate(context.Background(), infra.Core.Client, infra.Core.Worker.TaskQueue(), ""); err != nil {
			infra.Logger.Warn("start Nexus discovery; next module request will retry", "error", err)
		}
	}
}

// activate is called only by live module entry points, never construction.
func (m *Module) activate(ctx context.Context, tc client.Client, queue, namespace string) error {
	if m.dependencies == nil {
		return nil
	}
	if err := registerDiscovery(ctx, tc, queue, m.policy.Services); err != nil {
		return err
	}
	infra := m.dependencies.infra
	startReconciliation(infra.Pool, tc, namespace, infra.Logger)
	return nil
}
