// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// DataHallContext describes one configured NICo data hall without exposing
// credentials or mutable clients. API availability reflects configuration,
// not endpoint health.
type DataHallContext struct {
	Name        string `json:"name"`
	SiteID      string `json:"site_id"`
	RESTEnabled bool   `json:"rest_enabled"`
	GRPCEnabled bool   `json:"grpc_enabled"`
}

// Attrs exposes identity and capability metadata to Starlark without clients
// or credentials.
func (d *DataHallContext) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"name":          scriptrt.MakeStarValue("Connection name passed as data_hall to NICo calls.", d.Name),
		"site_id":       scriptrt.MakeStarValue("Configured NICo site ID, or empty when not configured. This does not automatically filter requests.", d.SiteID),
		"rest_enabled":  scriptrt.MakeStarValue("Whether a NICo REST route is configured.", d.RESTEnabled),
		"grpc_enabled":  scriptrt.MakeStarValue("Whether a NICo gRPC route is configured.", d.GRPCEnabled),
		"preferred_api": scriptrt.MakeStarValue("Preferred inventory API: rest when enabled, otherwise grpc.", d.preferredAPI()),
	}
}

// DataHallContexts returns detached configuration snapshots for non-workflow
// callers. Workflows use get_data_hall_contexts to record snapshots for replay.
func (m *Module) DataHallContexts() []*DataHallContext {
	contexts := make([]*DataHallContext, 0, len(m.config.DataHalls))
	for _, dh := range m.config.DataHalls {
		contexts = append(contexts, &DataHallContext{
			Name:        dh.Cluster,
			SiteID:      dh.SiteID,
			RESTEnabled: dh.restEnabled(),
			GRPCEnabled: dh.grpcEnabled(),
		})
	}
	return contexts
}

// preferredAPI defines the REST-first transport choice for consumers.
func (d *DataHallContext) preferredAPI() string {
	if d.RESTEnabled {
		return "rest"
	}
	return "grpc"
}

// getDataHallContexts snapshots capabilities so replay uses the configuration
// observed by the original workflow task, even after routes change.
func (m *Module) getDataHallContexts(ctx workflow.Context) ([]*DataHallContext, error) {
	var halls []*DataHallContext
	err := workflow.SideEffect(ctx, func(workflow.Context) interface{} {
		return m.DataHallContexts()
	}).Get(&halls)
	if err != nil {
		return nil, fmt.Errorf("decode data hall contexts: %w", err)
	}
	return halls, nil
}
