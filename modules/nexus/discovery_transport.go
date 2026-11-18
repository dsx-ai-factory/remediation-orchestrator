// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexus

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexusdiscovery"
)

// discoverService performs one bounded attempt in the shared discovery workflow.
// Endpoint lookup remains outside workflow code. Missing endpoints fail the
// attempt before scheduling a Nexus command; satellite failures are normal errors.
func discoverService(ctx workflow.Context, endpoint, service string) (nexusdiscovery.Description, error) {
	var description nexusdiscovery.Description
	checkCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: 5 * time.Second, ScheduleToCloseTimeout: 10 * time.Second, RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 1}})
	var checked checkEndpointResult
	if err := workflow.ExecuteActivity(checkCtx, "nexus/check_endpoint", checkEndpointArgs{Endpoint: endpoint}).Get(ctx, &checked); err != nil {
		return description, err
	}
	if checked.Missing {
		return description, fmt.Errorf("Nexus endpoint %q does not exist", endpoint)
	}
	future := workflow.NewNexusClient(endpoint, service).ExecuteOperation(ctx, nexusdiscovery.Operation, nil, workflow.NexusOperationOptions{CancellationType: workflow.NexusOperationCancellationTypeWaitCompleted, ScheduleToCloseTimeout: 10 * time.Second, ScheduleToStartTimeout: 10 * time.Second})
	err := workflow.Await(ctx, future.IsReady)
	if err == nil {
		err = future.Get(ctx, &description)
	} else {
		// A flush invalidates metadata immediately, but the attempt keeps its
		// slot until Temporal closes the canceled operation. Repeated flushes
		// must not accumulate operations past the server's per-run limit.
		cleanup, cancel := workflow.NewDisconnectedContext(ctx)
		defer cancel()
		_ = workflow.Await(cleanup, future.IsReady)
	}
	if err != nil {
		return description, err
	}
	return description, description.Validate(service)
}
