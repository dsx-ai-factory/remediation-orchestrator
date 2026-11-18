// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexus

import (
	"context"
	"time"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexusdiscovery"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexuslifecycle"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

func registerDiscovery(ctx context.Context, tc client.Client, queue string, services []nexuslifecycle.Service) error {
	_, err := workflowexec.Global().SignalWithStart(ctx, tc, workflowexec.GlobalStartRequest{ID: DiscoveryWorkflowID, Options: client.StartWorkflowOptions{TaskQueue: queue}}, discoveryRegister, services, DiscoveryWorkflowID, discoveryState{})
	return err
}

func queryDiscovery(ctx context.Context, tc client.Client, in discoveryQuery) (discoveryReply, error) {
	var out discoveryReply
	value, err := tc.QueryWorkflowWithOptions(ctx, &client.QueryWorkflowWithOptionsRequest{WorkflowID: DiscoveryWorkflowID, QueryType: discoveryQueryName, Args: []any{in}, QueryRejectCondition: enums.QUERY_REJECT_CONDITION_NOT_OPEN})
	if err != nil {
		return out, err
	}
	if value.QueryRejected != nil {
		return out, serviceerror.NewNotFound("Nexus discovery workflow is not running")
	}
	err = value.QueryResult.Get(&out)
	return out, err
}

// WaitForDiscovery only observes registrations supplied by live modules.
func WaitForDiscovery(ctx context.Context, tc client.Client, in nexusdiscovery.LookupRequest) (nexusdiscovery.ServiceDescription, error) {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		out, err := queryDiscovery(ctx, tc, discoveryQuery{Service: nexuslifecycle.Service{Endpoint: in.Endpoint, Name: in.Service}})
		if err == nil && out.Result.Ready {
			return nexusdiscovery.ServiceDescription{Endpoint: in.Endpoint, Description: out.Result.Description}, nil
		}
		select {
		case <-ctx.Done():
			return nexusdiscovery.ServiceDescription{}, ctx.Err()
		case <-ticker.C:
		}
	}
}
