// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nicogrpc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/secrets"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker/workertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

type fakeInvoker struct {
	invoke func(context.Context, string, any, any, ...grpc.CallOption) error
}

func TestActivityResolvesClientWhenCalled(t *testing.T) {
	worker := workertest.NewRecordingWorker()
	var resolved string
	var resolutionCount int
	var resolutionError error
	_, err := NewModule(worker, func(dataHall string) (RPCClient, error) {
		resolutionCount++
		resolved = dataHall
		if resolutionError != nil {
			return nil, resolutionError
		}
		return fakeInvoker{invoke: func(_ context.Context, _ string, _ any, response any, _ ...grpc.CallOption) error {
			response.(*nicopb.BuildInfo).GitSha = "test-revision"
			return nil
		}}, nil
	}, WithMethodSpecs([]MethodSpec{versionMethodSpec()}))
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	activity, ok := worker.Activities["nico/grpc/version"].(func(context.Context, activityRequest) (*activityResponse, error))
	if !ok {
		t.Fatal("nico/grpc/version activity was not registered")
	}
	result, err := activity(context.Background(), activityRequest{DataHall: "test-hall", Request: map[string]any{}})
	if err != nil {
		t.Fatalf("activity() error = %v", err)
	}
	var response nicopb.BuildInfo
	if err := protojson.Unmarshal(result.Response, &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resolutionCount != 1 || resolved != "test-hall" || response.GitSha != "test-revision" {
		t.Errorf("resolution count = %d, data hall = %q, response = %v; want one resolution for test-hall and test-revision", resolutionCount, resolved, result.Response)
	}

	want := errors.New("client unavailable")
	resolutionError = want
	if _, err := activity(context.Background(), activityRequest{DataHall: "test-hall"}); !errors.Is(err, want) {
		t.Errorf("activity() error = %v, want %v", err, want)
	}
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

func TestTypedRequestResolvesSecretsOnlyInsideActivity(t *testing.T) {
	logger := slogt.New(t)
	var suite testsuite.WorkflowTestSuite
	suite.SetLogger(temporallog.NewStructuredLogger(logger))
	environment := suite.NewTestWorkflowEnvironment()
	manager := secrets.NewManager(map[string]string{"TEST_CREDENTIAL": "test-secret-value"}, logger)
	environment.SetContextPropagators([]workflow.ContextPropagator{manager.NewContextPropagator()})
	worker := workertest.NewRecordingWorker()
	client := fakeInvoker{invoke: func(_ context.Context, method string, request, response any, _ ...grpc.CallOption) error {
		if method != "/forge.Forge/Echo" || request.(*nicopb.EchoRequest).Message != "test-secret-value" {
			return fmt.Errorf("activity did not resolve the Echo request's secret")
		}
		response.(*nicopb.EchoResponse).Message = "OK"
		return nil
	}}
	module, err := NewModule(worker, func(dataHall string) (RPCClient, error) {
		if dataHall != "test-hall" {
			return nil, fmt.Errorf("unexpected data hall %q", dataHall)
		}
		return client, nil
	}, WithMethodSpecs([]MethodSpec{generatedMethodSpecs[slices.IndexFunc(generatedMethodSpecs, func(spec MethodSpec) bool { return spec.Name == "echo" })]}))
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	types := append([]scriptrt.StarType{scriptrt.MakeStarType(module.Doc(), module)}, module.StarTypes()...)
	runtime := scriptrt.NewRuntimeWithModules(logger, scriptrt.NewModules(scriptrt.WithModule("nico", scriptrt.ModuleFunc(
		"Test NICo namespace.", func(_ *scriptrt.Session, _ *slog.Logger) scriptrt.StarDict {
			return scriptrt.StarDict{"grpc": scriptrt.MakeStarValue(module.Doc(), module)}
		}, types...,
	))))
	environment.RegisterActivityWithOptions(worker.Activities["nico/grpc/echo"], activity.RegisterOptions{Name: "nico/grpc/echo"})
	activities := 0
	environment.SetOnActivityStartedListener(func(_ *activity.Info, _ context.Context, args converter.EncodedValues) {
		activities++
		var request activityRequest
		if err := args.Get(&request); err != nil {
			t.Errorf("decode scheduled request: %v", err)
			return
		}
		if request.Request["message"] != "{secret:TEST_CREDENTIAL}" {
			t.Errorf("scheduled request contains %v, expected an unresolved secret placeholder", request.Request)
		}
	})
	environment.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
		repl := scriptrt.NewREPLSession(runtime, nil, scriptrt.WithTemporalThreadModifier(ctx))
		result, _, err := repl.Execute(`nico.grpc.echo(
    request=nico.grpc.EchoRequest(message="{secret:TEST_CREDENTIAL}"),
    data_hall="test-hall",
).message`)
		if err != nil {
			return "", err
		}
		message, _ := starlark.AsString(result)
		return message, nil
	})
	if err := environment.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error = %v", err)
	}
	var result string
	if err := environment.GetWorkflowResult(&result); err != nil || result != "OK" {
		t.Errorf("workflow result = %q, %v; expected OK", result, err)
	}
	if activities != 1 {
		t.Errorf("activity attempts = %d, expected one", activities)
	}
}

func (f fakeInvoker) Invoke(ctx context.Context, method string, request, response any, opts ...grpc.CallOption) error {
	return f.invoke(ctx, method, request, response, opts...)
}

func versionMethodSpec() MethodSpec {
	return MethodSpec{
		Name:        "version",
		FullMethod:  "/forge.Forge/Version",
		InputType:   "forge.VersionRequest",
		OutputType:  "forge.BuildInfo",
		NewRequest:  func() proto.Message { return &nicopb.VersionRequest{} },
		NewResponse: func() proto.Message { return &nicopb.BuildInfo{} },
	}
}
