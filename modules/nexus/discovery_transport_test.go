// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexus

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"
	nexusrpc "github.com/nexus-rpc/sdk-go/nexus"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/api/operatorservice/v1"
	"go.temporal.io/sdk/client"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"
	"google.golang.org/grpc"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexusdiscovery"
)

type endpointClient struct {
	client.Client
	operator operatorservice.OperatorServiceClient
}

func (c endpointClient) OperatorService() operatorservice.OperatorServiceClient { return c.operator }

type missingEndpointOperator struct {
	operatorservice.OperatorServiceClient
	err error
}

func (o missingEndpointOperator) ListNexusEndpoints(context.Context, *operatorservice.ListNexusEndpointsRequest, ...grpc.CallOption) (*operatorservice.ListNexusEndpointsResponse, error) {
	return &operatorservice.ListNexusEndpointsResponse{}, o.err
}

func TestDiscoveryRejectsMissingOrInaccessibleEndpoints(t *testing.T) {
	unavailable := errors.New("operator unavailable")
	for _, cause := range []error{nil, unavailable} {
		c := endpointClient{operator: missingEndpointOperator{err: cause}}
		err := validateEndpoint(t.Context(), c, "missing")
		if err == nil || (cause == nil && !strings.Contains(err.Error(), "does not exist")) || (cause != nil && !errors.Is(err, cause)) {
			t.Fatalf("cause=%v load error=%v", cause, err)
		}
	}
}

func TestDiscoveryValidatesRepliesAndPropagatesServiceFailures(t *testing.T) {
	valid := nexusdiscovery.Description{ProtocolVersion: nexusdiscovery.ProtocolVersion, Service: "inventory", Methods: []string{"ping"}}
	for _, tc := range []struct {
		name        string
		description nexusdiscovery.Description
		failure     bool
		wantError   bool
	}{
		{name: "registered methods", description: valid},
		{name: "unreachable service", failure: true, wantError: true},
		{name: "invalid response", description: nexusdiscovery.Description{ProtocolVersion: 2, Service: "inventory", Methods: []string{"ping"}}, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var suite testsuite.WorkflowTestSuite
			suite.SetLogger(temporallog.NewStructuredLogger(slogt.New(t)))
			env := suite.NewTestWorkflowEnvironment()
			service := nexusrpc.NewService("inventory")
			service.MustRegister(nexusrpc.NewSyncOperation(nexusdiscovery.Operation, func(context.Context, nexusrpc.NoValue, nexusrpc.StartOperationOptions) (nexusdiscovery.Description, error) {
				if tc.failure {
					return nexusdiscovery.Description{}, nexusrpc.NewHandlerErrorf(nexusrpc.HandlerErrorTypeNotFound, "service unavailable")
				}
				return tc.description, nil
			}))
			env.RegisterActivity(checkDiscoveryEndpoint)
			env.OnActivity(checkDiscoveryEndpoint, mock.Anything, "modules").Return(nil)
			env.RegisterNexusService(service)
			env.ExecuteWorkflow(discoverService, "modules", "inventory")
			err := env.GetWorkflowError()
			if (err != nil) != tc.wantError {
				t.Fatalf("error=%v", err)
			}
			if !tc.wantError {
				var description nexusdiscovery.Description
				if err := env.GetWorkflowResult(&description); err != nil {
					t.Fatal(err)
				}
				if description.OperationLabel("ping") != "ping" {
					t.Fatalf("description=%+v", description)
				}
			}
		})
	}
}
