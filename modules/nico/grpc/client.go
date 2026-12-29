// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nicogrpc

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"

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

func invoke(ctx context.Context, client RPCClient, spec gen.MethodSpec, requestTimeout time.Duration, args activityRequest, redactor common.Redactor) (*activityResponse, error) {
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
		return nil, fmt.Errorf("invoke %s: %w", spec.FullMethod, sanitizedRPCError(spec.FullMethod, invokeErr))
	}

	if redactor.Enabled() {
		redactMessage(response.ProtoReflect(), redactor)
	}
	responseJSON, marshalResponseErr := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(response)
	if marshalResponseErr != nil {
		return nil, fmt.Errorf("encode %s response failed", spec.OutputType)
	}
	return &activityResponse{Response: responseJSON}, nil
}

// Clear fields on the activity-owned response before Temporal records its result.
func redactMessage(msg protoreflect.Message, r common.Redactor) {
	owner := string(msg.Descriptor().FullName())
	msg.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if r.Matches(owner, string(fd.Name())) {
			msg.Clear(fd)
			return true
		}
		switch {
		case fd.IsMap():
			entries := v.Map()
			entries.Range(func(k protoreflect.MapKey, value protoreflect.Value) bool {
				if r.Matches(owner, k.String()) {
					entries.Clear(k)
				} else if fd.MapValue().Message() != nil {
					redactMessage(value.Message(), r)
				}
				return true
			})
		case fd.Message() == nil:
		case fd.IsList():
			list := v.List()
			for i := 0; i < list.Len(); i++ {
				redactMessage(list.Get(i).Message(), r)
			}
		default:
			redactMessage(v.Message(), r)
		}
		return true
	})
}

// Keep status-based retry decisions and distinguish an incomplete Redfish
// exchange without exposing remote descriptions or attached status details.
func sanitizedRPCError(method string, err error) error {
	remote := status.Convert(err)
	description := "request failed"
	if method == "/forge.Forge/RedfishBrowse" && remote.Code() == codes.Internal {
		for _, category := range []string{"Http request failed", "Error reading response body"} {
			if strings.Contains(remote.Message(), category) {
				description = category
				break
			}
		}
	}
	return status.Error(remote.Code(), description)
}
