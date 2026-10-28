// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nicogrpc

import (
	"context"
	"strings"
	"testing"
	"time"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	gen "github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/grpc/gen"
)

type fakeInvoker struct {
	invoke func(context.Context, string, any, any, ...grpc.CallOption) error
}

func (f fakeInvoker) Invoke(ctx context.Context, method string, request, response any, opts ...grpc.CallOption) error {
	return f.invoke(ctx, method, request, response, opts...)
}

func TestInvokeConvertsProtobufJSON(t *testing.T) {
	client := fakeInvoker{invoke: func(_ context.Context, method string, request, response any, _ ...grpc.CallOption) error {
		if method != "/forge.Forge/Version" {
			t.Errorf("method = %q, expected /forge.Forge/Version", method)
		}
		versionRequest, ok := request.(*nicopb.VersionRequest)
		if !ok {
			t.Fatalf("request type = %T, expected *v1.VersionRequest", request)
		}
		if !versionRequest.DisplayConfig {
			t.Errorf("request display_config = false, expected true")
		}
		buildInfo, ok := response.(*nicopb.BuildInfo)
		if !ok {
			t.Fatalf("response type = %T, expected *v1.BuildInfo", response)
		}
		buildInfo.BuildVersion = "v2.3.4"
		buildInfo.GitSha = "abc123"
		return nil
	}}
	result, err := invoke(
		context.Background(),
		client,
		versionMethodSpec(),
		time.Second,
		activityRequest{Request: map[string]any{"display_config": true}},
	)
	if err != nil {
		t.Fatalf("invoke() error = %v", err)
	}
	var response nicopb.BuildInfo
	if err := protojson.Unmarshal(result.Response, &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if actual, expected := response.BuildVersion, "v2.3.4"; actual != expected {
		t.Errorf("build_version = %v, expected %q", actual, expected)
	}
	if actual, expected := response.GitSha, "abc123"; actual != expected {
		t.Errorf("git_sha = %v, expected %q", actual, expected)
	}
}

func TestInvokeRejectsUnknownRequestField(t *testing.T) {
	invoked := false
	client := fakeInvoker{invoke: func(context.Context, string, any, any, ...grpc.CallOption) error {
		invoked = true
		return nil
	}}
	_, err := invoke(
		context.Background(),
		client,
		versionMethodSpec(),
		time.Second,
		activityRequest{Request: map[string]any{"not_a_field": true}},
	)
	if err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("invoke() error = %v, expected unknown field error", err)
	}
	if invoked {
		t.Errorf("gRPC method was invoked for an invalid request")
	}
}

func versionMethodSpec() gen.MethodSpec {
	return gen.MethodSpec{
		Name:        "version",
		FullMethod:  "/forge.Forge/Version",
		InputType:   "forge.VersionRequest",
		OutputType:  "forge.BuildInfo",
		NewRequest:  func() proto.Message { return &nicopb.VersionRequest{} },
		NewResponse: func() proto.Message { return &nicopb.BuildInfo{} },
	}
}
