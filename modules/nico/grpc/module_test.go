// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nicogrpc_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker/workertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/grpc"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

func TestNewModuleRegistersGeneratedUnaryMethods(t *testing.T) {
	worker := workertest.NewRecordingWorker()
	module, err := nicogrpc.NewModule(worker, unusedClient)
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}

	if _, ok := worker.Activities["nico/grpc/version"]; !ok {
		t.Errorf("nico/grpc/version was not registered")
	}
	if _, ok := worker.Activities["nico/grpc/scout_stream"]; ok {
		t.Errorf("streaming RPC was registered as an activity")
	}

	functions := module.ToStarDict(nil, nil)
	for _, name := range []string{"retry_policy", "no_retry", "retry_until_timeout", "version"} {
		if _, ok := functions[name]; !ok {
			t.Errorf("%s Starlark value was not exposed", name)
		}
	}

	parent, err := nico.NewModule(testNICOConfig(), workertest.NewRecordingWorker())
	if err != nil {
		t.Fatalf("nico.NewModule() error = %v", err)
	}
	t.Cleanup(func() {
		if err := parent.Close(); err != nil {
			t.Errorf("nico.Close() error = %v", err)
		}
	})
	runtime := scriptrt.NewRuntimeWithModules(
		slogt.New(t),
		scriptrt.NewModules(scriptrt.WithModule("nico", parent)),
	)
	if _, err := scriptrt.GenerateModuleDocs(runtime, scriptrt.MarkdownDocGenerator()); err != nil {
		t.Fatalf("GenerateModuleDocs() error = %v", err)
	}
	for name, function := range functions.Functions() {
		if name != "" && name[0] >= 'A' && name[0] <= 'Z' {
			// Message constructors use their own protobuf field binder, not RPC options.
			continue
		}
		if name == "retry_policy" {
			params, paramsErr := function.Params(runtime)
			if paramsErr != nil {
				t.Fatalf("%s Params() error = %v", name, paramsErr)
			}
			if len(params) != 4 {
				t.Fatalf("%s has %d Starlark parameters, expected 4", name, len(params))
			}
			continue
		}
		params, paramsErr := function.Params(runtime)
		if paramsErr != nil {
			t.Fatalf("%s Params() error = %v", name, paramsErr)
		}
		if len(params) < 2 {
			t.Fatalf("%s has %d Starlark parameters, expected at least two", name, len(params))
		}
		request := params[0]
		if request.Name != "request" || request.Optional || !strings.HasPrefix(request.Type, "nico.grpc.") {
			t.Errorf("%s request parameter = %+v, expected a required generated message", name, request)
		}
		returns, returnsErr := function.Returns(runtime)
		if returnsErr != nil || len(returns) != 1 || !strings.HasPrefix(returns[0].Type, "nico.grpc.") {
			t.Errorf("%s returns = %+v, %v; expected one generated message", name, returns, returnsErr)
		}
		dataHall := params[len(params)-2]
		if dataHall.Name != "data_hall" || !dataHall.Optional || dataHall.Default != "" {
			t.Errorf("%s data_hall parameter = %+v, expected optional data_hall=\"\"", name, dataHall)
		}
		retry := params[len(params)-1]
		if retry.Name != "retry" || !retry.Optional || retry.Default != starlark.None {
			t.Errorf("%s retry parameter = %+v, expected optional retry=None", name, retry)
		}
	}
}

func TestNewModuleUsesOptions(t *testing.T) {
	worker := workertest.NewRecordingWorker()
	module, err := nicogrpc.NewModule(
		worker,
		unusedClient,
		nicogrpc.WithMethodSpecs(testMethodSpecs()),
		nicogrpc.WithServiceMetadata(
			"test.Service",
			"test-revision",
			[]string{"test.Service.StreamOne", "test.Service.StreamTwo"},
		),
	)
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}

	if actual, expected := len(worker.Activities), 1; actual != expected {
		t.Fatalf("registered activity count = %d, expected %d", actual, expected)
	}
	if _, ok := worker.Activities["nico/grpc/test_method"]; !ok {
		t.Errorf("nico/grpc/test_method was not registered")
	}

	functions := module.ToStarDict(nil, nil)
	if actual, expected := len(functions), 5; actual != expected {
		t.Errorf("Starlark value count = %d, expected %d", actual, expected)
	}
	if _, ok := functions["test_method"]; !ok {
		t.Errorf("test_method Starlark function was not exposed")
	}

	for _, expected := range []string{"test.Service", "test-revision", "2 streaming RPCs"} {
		if !strings.Contains(module.Doc(), expected) {
			t.Errorf("Doc() does not contain %q", expected)
		}
	}
}

func TestNewModuleRejectsInvalidRequestTimeout(t *testing.T) {
	worker := workertest.NewRecordingWorker()
	for _, timeout := range []time.Duration{0, -time.Second, 30 * time.Minute} {
		if _, err := nicogrpc.NewModule(worker, unusedClient, nicogrpc.WithRequestTimeout(timeout)); err == nil {
			t.Errorf("NewModule() with timeout %s succeeded", timeout)
		}
	}
}

func TestRPCRejectsInvalidRequestsBeforeSchedulingActivity(t *testing.T) {
	runtime := newMessageRuntime(t)
	tests := []struct {
		name    string
		call    string
		wantErr string
	}{
		{"missing request", `nico.grpc.version()`, `missing required argument "request"`},
		{"dictionary request", `nico.grpc.version(request={})`, "expected type *nicogrpc.VersionRequest"},
		{"wrong message", `nico.grpc.version(request=nico.grpc.EchoRequest())`, "request must be forge.VersionRequest, got forge.EchoRequest"},
		{"None request", `nico.grpc.version(request=None)`, "request cannot be None"},
		{"invalid retry", `nico.grpc.version(request=nico.grpc.VersionRequest(), retry="retry")`, "retry must be None or a policy"},
		{"malformed secret", `nico.grpc.echo(request=nico.grpc.EchoRequest(message="{secret:UNCLOSED"))`, "malformed secret placeholder"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var suite testsuite.WorkflowTestSuite
			suite.SetLogger(temporallog.NewStructuredLogger(slogt.New(t)))
			environment := suite.NewTestWorkflowEnvironment()
			activities := 0
			environment.SetOnActivityStartedListener(func(_ *activity.Info, _ context.Context, _ converter.EncodedValues) {
				activities++
			})
			environment.ExecuteWorkflow(func(ctx workflow.Context) error {
				repl := scriptrt.NewREPLSession(runtime, nil, scriptrt.WithTemporalThreadModifier(ctx))
				_, _, err := repl.Execute(test.call)
				return err
			})
			if err := environment.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Errorf("workflow error = %v; expected %q", err, test.wantErr)
			}
			if activities != 0 {
				t.Errorf("scheduled %d activities for an invalid request", activities)
			}
		})
	}
}

func testNICOConfig() *nico.ModuleConfig {
	return &nico.ModuleConfig{
		DisableNICoREST:     true,
		AdminGRPCAuthority:  "nico.example.test",
		AdminClientCertPath: "/run/secrets/client.crt",
		AdminClientKeyPath:  "/run/secrets/client.key",
		AdminRootCAPath:     "/run/secrets/ca.crt",
		DataHalls: []nico.DataHallConfig{{
			Cluster:       "test-hall",
			AdminGRPCAddr: "nico.example.test:443",
		}},
	}
}

func testMethodSpecs() []nicogrpc.MethodSpec {
	return []nicogrpc.MethodSpec{{
		Name:          "test_method",
		FullMethod:    "/test.Service/TestMethod",
		InputType:     "google.protobuf.Empty",
		OutputType:    "google.protobuf.Empty",
		Documentation: "Test method.",
		NewRequest:    func() proto.Message { return &emptypb.Empty{} },
		NewResponse:   func() proto.Message { return &emptypb.Empty{} },
	}}
}

func unusedClient(string) (nicogrpc.RPCClient, error) {
	return nil, nil
}
