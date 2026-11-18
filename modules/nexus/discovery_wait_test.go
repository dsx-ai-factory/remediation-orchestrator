// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexus

import (
	"context"
	"errors"
	"testing"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/query/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
)

type closedDiscoveryClient struct {
	client.Client
	t *testing.T
}

func (c closedDiscoveryClient) QueryWorkflowWithOptions(_ context.Context, in *client.QueryWorkflowWithOptionsRequest) (*client.QueryWorkflowWithOptionsResponse, error) {
	if in.WorkflowID != DiscoveryWorkflowID || in.QueryRejectCondition != enums.QUERY_REJECT_CONDITION_NOT_OPEN {
		c.t.Fatal("lookup may serve a stopped coordinator's cache")
	}
	return &client.QueryWorkflowWithOptionsResponse{QueryRejected: &query.QueryRejected{Status: enums.WORKFLOW_EXECUTION_STATUS_TERMINATED}}, nil
}

func TestDiscoveryLookupRejectsStoppedCoordinator(t *testing.T) {
	_, err := queryDiscovery(t.Context(), closedDiscoveryClient{t: t}, discoveryQuery{})
	var missing *serviceerror.NotFound
	if !errors.As(err, &missing) {
		t.Fatalf("closed discovery was not eligible for recreation: %v", err)
	}
}
