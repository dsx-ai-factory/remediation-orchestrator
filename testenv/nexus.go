// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package testenv

import (
	"context"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/moduleloader"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nexus"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexusdiscovery"
)

func (env *Environment) WaitForNexusDiscovery(ctx context.Context, tenantID, endpoint, service string) (nexusdiscovery.ServiceDescription, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// Resolve the tenant through live module loading, which applies the module's
	// persistent-workflow declarations before waiting for discovery.
	builder, _ := moduleloader.NewCachedDynamicHTTPMuxBuilder(env.logger, env.TenantManager, moduleloader.ModuleInfra{Infra: modules.Infra{Pool: env.Pool, Logger: env.logger, Store: env.Store, TenantWorkflowExecutor: env.TenantWorkflowExecutor}})
	ctx = temporalutil.WithTemporalRuntimeContext(ctx, temporalutil.TemporalRuntimeContext{Client: env.TemporalService.GetClient(), TaskQueue: env.TemporalWorker.TaskQueue()})
	if _, err := builder(ctx, tenantID); err != nil {
		return nexusdiscovery.ServiceDescription{}, err
	}
	return env.WaitForConfiguredNexusDiscovery(ctx, nexusdiscovery.LookupRequest{Endpoint: endpoint, Service: service})
}

func (env *Environment) WaitForConfiguredNexusDiscovery(ctx context.Context, request nexusdiscovery.LookupRequest) (nexusdiscovery.ServiceDescription, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return nexus.WaitForDiscovery(ctx, env.TemporalService.GetClient(), request)
}
