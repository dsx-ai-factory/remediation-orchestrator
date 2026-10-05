// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package agentrelay

import (
	"context"
	"errors"
	"fmt"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const forgeMethodPrefix = "/forge.Forge/"

var unaryForgeMethods = func() map[string]struct{} {
	methods := make(map[string]struct{})
	service := nicopb.File_nico_nico_proto.Services().ByName("Forge")
	for index := 0; index < service.Methods().Len(); index++ {
		method := service.Methods().Get(index)
		if method.IsStreamingClient() || method.IsStreamingServer() {
			continue
		}
		methods[forgeMethodPrefix+string(method.Name())] = struct{}{}
	}
	return methods
}()

// GRPCRequest avoids depending on an inbound gRPC stream so both the current
// relay and the call-home transport can execute the same NICo operation.
type GRPCRequest struct {
	Method    string
	RequestID string
	Payload   []byte
}

// GRPCResponse keeps NICo's opaque payload and metadata together so either
// transport can return the result without depending on NICo protobuf types.
type GRPCResponse struct {
	Payload []byte
	Header  metadata.MD
	Trailer metadata.MD
}

// GRPCExecutor owns method validation and the fixed NICo connection so
// transports cannot redirect requests or implement different relay policies.
type GRPCExecutor struct {
	upstream *grpc.ClientConn
	metrics  *Metrics
}

// NewGRPCExecutor rejects configuration errors before accepting requests.
func NewGRPCExecutor(upstream *grpc.ClientConn, metrics *Metrics) (*GRPCExecutor, error) {
	if upstream == nil {
		return nil, errors.New("nico gRPC connection is required")
	}
	if metrics == nil {
		return nil, errors.New("metrics are required")
	}
	return &GRPCExecutor{upstream: upstream, metrics: metrics}, nil
}

// ExecuteUnary validates and invokes one opaque unary Forge request.
func (e *GRPCExecutor) ExecuteUnary(ctx context.Context, request GRPCRequest) (GRPCResponse, error) {
	if err := e.validateMethod(request.Method); err != nil {
		return GRPCResponse{}, err
	}

	var response GRPCResponse
	outgoing := metadata.MD{}
	if request.RequestID != "" {
		outgoing.Set("x-request-id", request.RequestID)
	}
	err := e.upstream.Invoke(
		metadata.NewOutgoingContext(ctx, outgoing),
		request.Method,
		&request.Payload,
		&response.Payload,
		grpc.ForceCodec(rawCodec{}),
		grpc.Header(&response.Header),
		grpc.Trailer(&response.Trailer),
	)
	e.metrics.observeUpstreamRequest(ctx, protocolGRPC, request.Method, status.Code(err).String())
	return response, err
}

func (e *GRPCExecutor) validateMethod(method string) error {
	if _, supported := unaryForgeMethods[method]; !supported {
		return status.Errorf(codes.Unimplemented, "unsupported unary gRPC method %q", method)
	}
	return nil
}

type rawCodec struct{}

func (rawCodec) Name() string { return "proto" }

func (rawCodec) Marshal(value any) ([]byte, error) {
	message, ok := value.(*[]byte)
	if !ok {
		return nil, fmt.Errorf("marshal unsupported gRPC message type %T", value)
	}
	return *message, nil
}

func (rawCodec) Unmarshal(data []byte, value any) error {
	message, ok := value.(*[]byte)
	if !ok {
		return fmt.Errorf("unmarshal unsupported gRPC message type %T", value)
	}
	*message = append((*message)[:0], data...)
	return nil
}
