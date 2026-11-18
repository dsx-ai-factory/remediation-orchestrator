// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexusdiscovery"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/query/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
)

type discoveryWaitClient struct {
	client.Client
	query func() (*client.QueryWorkflowWithOptionsResponse, error)
}

func (c discoveryWaitClient) QueryWorkflowWithOptions(context.Context, *client.QueryWorkflowWithOptionsRequest) (*client.QueryWorkflowWithOptionsResponse, error) {
	return c.query()
}

type discoveryWaitValue struct {
	reply discoveryReply
	err   error
}

func (v discoveryWaitValue) HasValue() bool { return true }
func (v discoveryWaitValue) Get(out any) error {
	if v.err != nil {
		return v.err
	}
	*out.(*discoveryReply) = v.reply
	return nil
}

func TestWaitForDiscoveryPreservesQueryAndDecodeErrors(t *testing.T) {
	for _, decode := range []bool{false, true} {
		want := errors.New("decode discovery response")
		if !decode {
			want = serviceerror.NewPermissionDenied("discovery query denied", "")
		}
		t.Run(want.Error(), func(t *testing.T) {
			calls := 0
			tc := discoveryWaitClient{query: func() (*client.QueryWorkflowWithOptionsResponse, error) {
				calls++
				if decode {
					return &client.QueryWorkflowWithOptionsResponse{QueryResult: discoveryWaitValue{err: want}}, nil
				}
				return nil, want
			}}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			_, err := WaitForDiscovery(ctx, tc, nexusdiscovery.LookupRequest{})
			if !errors.Is(err, want) || calls != 1 {
				t.Fatalf("error=%v calls=%d; want original error after one query", err, calls)
			}
		})
	}
}

func TestWaitForDiscoveryPollsMissingAndPendingUntilReady(t *testing.T) {
	calls := 0
	want := nexusdiscovery.Description{ProtocolVersion: nexusdiscovery.ProtocolVersion, Service: "inventory", Methods: []string{"reserve"}}
	tc := discoveryWaitClient{query: func() (*client.QueryWorkflowWithOptionsResponse, error) {
		calls++
		if calls == 1 {
			return nil, serviceerror.NewNotFound("not registered yet")
		}
		if calls == 2 {
			return nil, serviceerror.NewQueryFailed("unknown queryType discovery. KnownQueryTypes=[__stack_trace]")
		}
		return &client.QueryWorkflowWithOptionsResponse{QueryResult: discoveryWaitValue{reply: discoveryReply{Registered: true, Result: nexusdiscovery.LookupResult{Ready: calls >= 4, Description: want}}}}, nil
	}}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	out, err := WaitForDiscovery(ctx, tc, nexusdiscovery.LookupRequest{Endpoint: "satellite", Service: "inventory"})
	if err != nil || calls != 4 || out.Endpoint != "satellite" || out.Service != want.Service || out.ProtocolVersion != want.ProtocolVersion || len(out.Methods) != 1 || out.Methods[0] != "reserve" {
		t.Fatalf("description=%+v error=%v calls=%d", out, err, calls)
	}
}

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

func TestWaitForDiscoveryDoesNotHideQueryHandlerFailures(t *testing.T) {
	want := serviceerror.NewQueryFailed("invalid discovery request")
	tc := discoveryWaitClient{query: func() (*client.QueryWorkflowWithOptionsResponse, error) { return nil, want }}
	_, err := WaitForDiscovery(t.Context(), tc, nexusdiscovery.LookupRequest{})
	if !errors.Is(err, want) {
		t.Fatalf("query failure=%v", err)
	}
}
