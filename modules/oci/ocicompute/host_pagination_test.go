// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ocicompute

import (
	"context"
	"errors"
	"testing"

	"github.com/oracle/oci-go-sdk/v65/core"
	"go.temporal.io/sdk/testsuite"
)

type pagedHostClient struct {
	mockComputeClient
	list func(core.ListComputeHostsRequest) (core.ListComputeHostsResponse, error)
}

func (c *pagedHostClient) ListComputeHosts(_ context.Context, req core.ListComputeHostsRequest) (core.ListComputeHostsResponse, error) {
	return c.list(req)
}

func TestListComputeHostsConsumesPagesAndRejectsPartialResults(t *testing.T) {
	for _, failSecond := range []bool{false, true} {
		t.Run(map[bool]string{false: "all pages", true: "later page fails"}[failSecond], func(t *testing.T) {
			calls := 0
			client := &pagedHostClient{list: func(req core.ListComputeHostsRequest) (core.ListComputeHostsResponse, error) {
				calls++
				if req.CompartmentId == nil || *req.CompartmentId != "compartment" || req.NetworkResourceId == nil || *req.NetworkResourceId != "fabric" || req.ComputeHostLifecycleState == nil || *req.ComputeHostLifecycleState != "AVAILABLE" || req.ComputeHostHealth == nil || *req.ComputeHostHealth != "HEALTHY" || req.OpcRequestId == nil || *req.OpcRequestId != "request" {
					t.Errorf("lost filters: %+v", req)
				}
				if calls == 1 {
					if req.Page != nil {
						t.Error("first page has cursor")
					}
					return core.ListComputeHostsResponse{ComputeHostCollection: core.ComputeHostCollection{Items: []core.ComputeHostSummary{{Id: ptr("first")}}}, OpcNextPage: ptr("next")}, nil
				}
				if calls != 2 || req.Page == nil || *req.Page != "next" {
					t.Fatalf("unexpected page request: %+v", req)
				}
				if failSecond {
					return core.ListComputeHostsResponse{}, errors.New("synthetic later page failure")
				}
				return core.ListComputeHostsResponse{ComputeHostCollection: core.ComputeHostCollection{Items: []core.ComputeHostSummary{{Id: ptr("target")}}}, OpcRequestId: ptr("last-request")}, nil
			}}
			a := newActivity(client)
			env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
			fn := func(ctx context.Context) (*core.ListComputeHostsResponse, error) {
				return a.listComputeHosts(ctx, "request", "compartment", "fabric", &listComputeHostsOptionalFilters{LifecycleState: core.ComputeHostLifecycleStateAvailable, Health: core.ComputeHostHealthHealthy})
			}
			env.RegisterActivity(fn)
			value, err := env.ExecuteActivity(fn)
			if calls != 2 {
				t.Fatalf("calls=%d, want 2", calls)
			}
			if failSecond {
				if err == nil {
					t.Fatal("later page failure was ignored")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var result core.ListComputeHostsResponse
			if err := value.Get(&result); err != nil {
				t.Fatal(err)
			}
			if len(result.Items) != 2 || *result.Items[1].Id != "target" || result.OpcRequestId == nil || *result.OpcRequestId != "last-request" || result.OpcNextPage != nil {
				t.Fatalf("combined response: %+v", result)
			}
		})
	}
}
