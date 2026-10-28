// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nicogrpc

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/common"
	gen "github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/grpc/gen"
)

// RPCClient lets generated bindings use an existing NICo connection without
// depending on its concrete client type.
type RPCClient interface {
	Invoke(context.Context, string, any, any, ...grpc.CallOption) error
}

type activityRequest struct {
	DataHall string         `json:"data_hall"`
	Request  map[string]any `json:"request"`
}

type activityResponse struct {
	Response json.RawMessage `json:"response"`
}

func invoke(ctx context.Context, client RPCClient, spec gen.MethodSpec, requestTimeout time.Duration, args activityRequest) (*activityResponse, error) {
	requestValues, expandErr := common.ExpandSecretPlaceholders(ctx, args.Request)
	if expandErr != nil {
		return nil, fmt.Errorf("resolve %s request secrets: %w", spec.InputType, expandErr)
	}
	if requestValues == nil {
		requestValues = map[string]any{}
	}

	request := spec.NewRequest()
	requestJSON, marshalRequestErr := json.Marshal(requestValues)
	if marshalRequestErr != nil {
		return nil, fmt.Errorf("encode %s request: %w", spec.InputType, marshalRequestErr)
	}
	if unmarshalRequestErr := protojson.Unmarshal(requestJSON, request); unmarshalRequestErr != nil {
		return nil, fmt.Errorf("decode %s request: %w", spec.InputType, unmarshalRequestErr)
	}

	response := spec.NewResponse()
	callCtx := ctx
	cancel := func() {}
	if requestTimeout > 0 {
		callCtx, cancel = context.WithTimeout(ctx, requestTimeout)
	}
	defer cancel()
	if invokeErr := client.Invoke(callCtx, spec.FullMethod, request, response); invokeErr != nil {
		return nil, fmt.Errorf("invoke %s: %w", spec.FullMethod, invokeErr)
	}

	responseJSON, marshalResponseErr := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(response)
	if marshalResponseErr != nil {
		return nil, fmt.Errorf("encode %s response: %w", spec.OutputType, marshalResponseErr)
	}
	return &activityResponse{Response: responseJSON}, nil
}
