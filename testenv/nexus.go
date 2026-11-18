// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package testenv

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/moduleloader"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nexus"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexusdiscovery"
	"github.com/google/uuid"
)

func (env *Environment) WaitForNexusDiscovery(ctx context.Context, tenantID, endpoint, service string) (nexusdiscovery.ServiceDescription, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	snapshot, err := env.TenantManager.GetDynamicConfigSnapshot(ctx, tenantID)
	if err != nil {
		return nexusdiscovery.ServiceDescription{}, err
	}
	built, err := moduleloader.BuildHTTPMuxFromTOML(env.logger, snapshot.ConfigTOML, moduleloader.ModuleInfra{Infra: modules.Infra{Pool: env.Pool, Logger: env.logger, Store: env.Store, TenantWorkflowExecutor: env.TenantWorkflowExecutor}})
	if err != nil {
		return nexusdiscovery.ServiceDescription{}, err
	}
	// Exercise the ordinary module-owned route using the configured tenant,
	// including fixtures that rebuild a module in an otherwise static host.
	request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/nexus/discovery/flushes/"+uuid.NewString(), nil)
	response := httptest.NewRecorder()
	temporalutil.WithTemporalRuntimeMiddleware(env.TemporalService.GetClient(), env.TemporalWorker.TaskQueue(), env.TemporalService.GetNamespace(), built.Mux).ServeHTTP(response, request)
	if response.Code != http.StatusNotFound && response.Code != http.StatusOK {
		return nexusdiscovery.ServiceDescription{}, fmt.Errorf("activate tenant Nexus module: %d", response.Code)
	}
	return env.WaitForConfiguredNexusDiscovery(ctx, nexusdiscovery.LookupRequest{Endpoint: endpoint, Service: service})
}

func (env *Environment) WaitForConfiguredNexusDiscovery(ctx context.Context, request nexusdiscovery.LookupRequest) (nexusdiscovery.ServiceDescription, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return nexus.WaitForDiscovery(ctx, env.TemporalService.GetClient(), request)
}
