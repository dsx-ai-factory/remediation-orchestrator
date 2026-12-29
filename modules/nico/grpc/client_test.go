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
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/common"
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
		activityRequest{Request: map[string]any{"display_config": true}}, common.Redactor{},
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
		activityRequest{Request: map[string]any{"not_a_field": true}}, common.Redactor{},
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

func TestExpectedMachineActivityRedaction(t *testing.T) {
	const machine = `{"bmc_username":"synthetic-user","bmc_password":"synthetic-password","chassis_serial_number":"synthetic-serial","metadata":{"labels":[{"key":"ServerName","value":"node-01"}]}}`
	for _, method := range []string{"get_expected_machine", "get_all_expected_machines"} {
		t.Run(method, func(t *testing.T) {
			for _, spec := range gen.MethodSpecs() {
				if spec.Name != method {
					continue
				}
				client := fakeInvoker{invoke: func(_ context.Context, _ string, _, response any, _ ...grpc.CallOption) error {
					body := machine
					if method == "get_all_expected_machines" {
						body = `{"expected_machines":[` + machine + "," + machine + `]}`
					}
					return protojson.Unmarshal([]byte(body), response.(proto.Message))
				}}
				for _, tt := range []struct {
					fields                                 []string
					keepUsername, keepPassword, keepSerial bool
				}{
					{nil, true, true, true},
					{[]string{"*_password"}, true, false, true},
					{[]string{"bmc_username", "*_password"}, false, false, true},
					{[]string{"forge.ExpectedMachine.chassisSerialNumber"}, true, true, false},
					{[]string{}, true, true, true},
				} {
					r, err := common.NewRedactor(tt.fields)
					if err != nil {
						t.Fatal(err)
					}
					result, invokeErr := invoke(t.Context(), client, spec, time.Second, activityRequest{}, r)
					if invokeErr != nil {
						t.Fatal(invokeErr)
					}
					data := string(result.Response)
					if strings.Contains(data, "synthetic-user") != tt.keepUsername || strings.Contains(data, "synthetic-password") != tt.keepPassword || strings.Contains(data, "synthetic-serial") != tt.keepSerial || !strings.Contains(data, "node-01") {
						t.Errorf("fields %#v: unexpected activity result %s", tt.fields, data)
					}
				}
				return
			}
			t.Fatal("missing generated method")
		})
	}
}

func TestInvokeOmitsRemoteErrorDetails(t *testing.T) {
	client := fakeInvoker{invoke: func(context.Context, string, any, any, ...grpc.CallOption) error {
		return status.Error(codes.PermissionDenied, "synthetic-secret")
	}}
	_, err := invoke(t.Context(), client, versionMethodSpec(), time.Second, activityRequest{}, common.Redactor{})
	if err == nil || strings.Contains(err.Error(), "synthetic-secret") || !strings.Contains(err.Error(), "rpc error: code = PermissionDenied desc = ") || status.Code(err) != codes.PermissionDenied {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRedfishErrorCategories(t *testing.T) {
	for _, tt := range []struct {
		code         codes.Code
		remote, want string
	}{
		{codes.Internal, "Http request failed: synthetic-secret", "Http request failed"},
		{codes.Internal, "Error reading response body: synthetic-secret", "Error reading response body"},
		{codes.Internal, "synthetic-secret", "request failed"},
		{codes.DeadlineExceeded, "synthetic-secret", "request failed"},
	} {
		err := sanitizedRPCError("/forge.Forge/RedfishBrowse", status.Error(tt.code, tt.remote))
		if err.Error() != status.Error(tt.code, tt.want).Error() {
			t.Errorf("unexpected sanitized status: %v", err)
		}
	}
}

func TestBmcSessionTokenOmitted(t *testing.T) {
	r, err := common.NewRedactor([]string{"session_token"})
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range gen.MethodSpecs() {
		if spec.Name != "get_bmc_credentials" {
			continue
		}
		client := fakeInvoker{invoke: func(_ context.Context, _ string, _, response any, _ ...grpc.CallOption) error {
			return protojson.Unmarshal([]byte(`{"credentials":{"session_token":{"token":"synthetic-session"}}}`), response.(proto.Message))
		}}
		result, invokeErr := invoke(t.Context(), client, spec, time.Second, activityRequest{}, r)
		if invokeErr != nil {
			t.Fatal(invokeErr)
		}
		if strings.Contains(string(result.Response), "synthetic-session") {
			t.Error("session token in activity response")
		}
		return
	}
	t.Fatal("missing generated method")
}
