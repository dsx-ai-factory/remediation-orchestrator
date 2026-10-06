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
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/secrets"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

const (
	activityModuleName    = "nico"
	activityNamePrefix    = "grpc/"
	defaultRequestTimeout = 30 * time.Second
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

type methodBinding struct {
	spec    MethodSpec
	execute temporalutil.ExecuteActivityFunc[activityRequest, activityResponse]
}

// ModuleOption configures Module construction.
type ModuleOption func(*Module)

// WithMethodSpecs overrides the one-request, one-response gRPC methods exposed by the module.
func WithMethodSpecs(specs []MethodSpec) ModuleOption {
	return func(module *Module) {
		module.methodSpecs = slices.Clone(specs)
	}
}

// WithServiceMetadata overrides the schema metadata reported by the module.
func WithServiceMetadata(serviceName, sourceRevision string, skippedStreamingMethods []string) ModuleOption {
	return func(module *Module) {
		module.serviceName = serviceName
		module.sourceRevision = sourceRevision
		module.skippedStreamingMethods = slices.Clone(skippedStreamingMethods)
	}
}

// WithRequestTimeout sets the maximum time spent on one NICo gRPC request.
func WithRequestTimeout(timeout time.Duration) ModuleOption {
	return func(module *Module) {
		module.requestTimeout = timeout
	}
}

// Module exposes generated Core gRPC methods to workflows.
type Module struct {
	methodSpecs             []MethodSpec
	messageSpecs            []messageSpec
	messages                *messageRegistry
	serviceName             string
	sourceRevision          string
	skippedStreamingMethods []string
	bindings                []methodBinding
	resolveClient           func(string) (RPCClient, error)
	requestTimeout          time.Duration
}

// NewModule registers every one-request, one-response RPC from the schema used
// to generate the method catalog.
func NewModule(w worker.Worker, resolveClient func(string) (RPCClient, error), opts ...ModuleOption) (*Module, error) {
	if w == nil {
		return nil, fmt.Errorf("nico.grpc: nil worker")
	}
	if resolveClient == nil {
		return nil, fmt.Errorf("nico.grpc: nil client resolver")
	}

	m := &Module{
		methodSpecs:             slices.Clone(generatedMethodSpecs),
		messageSpecs:            slices.Clone(generatedMessageSpecs),
		serviceName:             generatedServiceName,
		sourceRevision:          generatedSourceRevision,
		skippedStreamingMethods: slices.Clone(generatedSkippedStreamingMethods),
		resolveClient:           resolveClient,
		requestTimeout:          defaultRequestTimeout,
	}
	for _, option := range opts {
		option(m)
	}
	if m.requestTimeout <= 0 || m.requestTimeout >= temporalutil.DefaultFastTimeout.StartToClose {
		return nil, fmt.Errorf("nico.grpc: request timeout must be positive and less than %s", temporalutil.DefaultFastTimeout.StartToClose)
	}
	m.messages = newMessageRegistry(m.messageSpecs, m.methodSpecs)
	m.bindings = make([]methodBinding, 0, len(m.methodSpecs))
	for _, spec := range m.methodSpecs {
		handler := func(ctx context.Context, args activityRequest) (*activityResponse, error) {
			client, err := m.resolveClient(args.DataHall)
			if err != nil {
				return nil, err
			}
			return invoke(ctx, client, spec, m.requestTimeout, args)
		}
		m.bindings = append(m.bindings, methodBinding{
			spec: spec,
			execute: temporalutil.RegisterActivity(
				w,
				activityModuleName,
				activityNamePrefix+spec.Name,
				handler,
				temporalutil.DefaultFastTimeout,
				temporalutil.WithActivityRetryPolicy(&temporal.RetryPolicy{MaximumAttempts: 1}),
			),
		})
	}
	return m, nil
}

// Doc implements scriptrt.Module.
func (m *Module) Doc() string {
	return fmt.Sprintf(
		"Generated binding for all %d one-request, one-response RPCs in %s at revision %s. Each RPC requires its generated request type and returns its generated response type. Message fields use protobuf names. All fields are optional. None leaves a field unset; supply at most one alternative in each oneof. Constructor fields are omitted from help; refer to the protobuf schema. Request strings may contain `{secret:NAME}` placeholders, which are resolved only inside the activity. The target server may return Unimplemented for unsupported RPCs; %d streaming RPCs are not exposed as activities. API documentation: https://docs.nvidia.com/infra-controller/documentation/overview/what-is-nico",
		len(m.bindings), m.serviceName, m.sourceRevision, len(m.skippedStreamingMethods),
	)
}

// StarTypes implements scriptrt.Module.
func (m *Module) StarTypes() []scriptrt.StarType {
	return append([]scriptrt.StarType{
		scriptrt.MakeStarType("Temporal retry policy for one NICo gRPC activity.", &RetryPolicy{}),
	}, m.messages.starTypes()...)
}

// Attrs exposes the generated bindings as the nico.grpc namespace.
func (m *Module) Attrs() scriptrt.StarDict {
	return m.ToStarDict(nil, nil)
}

// ToStarDict implements scriptrt.Module.
func (m *Module) ToStarDict(_ *scriptrt.Session, _ *slog.Logger) scriptrt.StarDict {
	dict := make(scriptrt.StarDict, len(m.bindings)+len(m.messages.specs)+3)
	for _, spec := range m.messages.specs {
		dict[spec.name] = &messageConstructor{registry: m.messages, spec: spec}
	}
	dict["no_retry"] = scriptrt.MakeStarValue(
		"Disable automatic retries for a NICo gRPC call.",
		&RetryPolicy{MaximumAttempts: 1},
	)
	dict["retry_until_timeout"] = scriptrt.MakeStarValue(
		"Remove the attempt limit for a NICo gRPC call; its activity timeout still bounds retries.",
		&RetryPolicy{MaximumAttempts: 0},
	)
	dict["retry_policy"] = scriptrt.MakeStarFn(
		"Build a bounded Temporal activity retry policy for a NICo gRPC call. Zero interval and backoff values use Temporal defaults.",
		[]scriptrt.Param{
			{Name: "maximum_attempts", Doc: "Maximum activity attempts; one disables retries."},
			{Name: "initial_interval", Doc: "Delay before the first retry.", Optional: true, Default: time.Duration(0)},
			{Name: "backoff_coefficient", Doc: "Multiplier applied to each retry delay.", Optional: true, Default: float64(0)},
			{Name: "maximum_interval", Doc: "Maximum delay between retries.", Optional: true, Default: time.Duration(0)},
		},
		[]scriptrt.Return{{Name: "policy", Doc: "Retry policy accepted by every NICo gRPC function."}},
		NewRetryPolicyForStarlark,
		scriptrt.AllowDuringValidation(),
	)
	for _, binding := range m.bindings {
		documentation := binding.spec.Documentation
		if documentation == "" {
			documentation = fmt.Sprintf("Invoke %s.", binding.spec.FullMethod)
		}
		dict[binding.spec.Name] = scriptrt.MakeStarFn(
			documentation,
			[]scriptrt.Param{
				{
					Name: "request",
					Doc:  fmt.Sprintf("Generated %s request. Pass an empty message when no fields are needed.", binding.spec.InputType),
				},
				{
					Name:     "data_hall",
					Doc:      "Configured data hall (connection) name; optional when exactly one is configured.",
					Optional: true,
					Default:  "",
				},
				StarlarkRetryPolicyParam(),
			},
			[]scriptrt.Return{{
				Name: "response",
				Doc:  fmt.Sprintf("Generated %s response with typed protobuf field attributes.", binding.spec.OutputType),
			}},
			m.methodFunction(binding),
		)
	}
	return dict
}

// methodFunction gives the shared binder concrete generated Go types, so its
// normal type checks and documentation apply without changing scriptrt.
func (m *Module) methodFunction(binding methodBinding) any {
	requestType := reflect.TypeOf(m.messages.wrap(binding.spec.NewRequest()))
	responseType := reflect.TypeOf(m.messages.wrap(binding.spec.NewResponse()))
	functionType := reflect.FuncOf(
		[]reflect.Type{reflect.TypeFor[workflow.Context](), requestType, reflect.TypeFor[string](), reflect.TypeFor[starlark.Value]()},
		[]reflect.Type{responseType, reflect.TypeFor[error]()}, false,
	)
	return reflect.MakeFunc(functionType, func(args []reflect.Value) []reflect.Value {
		responseValue := reflect.Zero(responseType)
		errorValue := reflect.Zero(reflect.TypeFor[error]())
		if args[1].IsNil() {
			return []reflect.Value{responseValue, reflect.ValueOf(fmt.Errorf("nico.grpc.%s: request cannot be None", binding.spec.Name))}
		}
		request := args[1].Interface().(typedMessage)
		// Go permits conversion between wrappers with identical layouts. The
		// underlying protobuf descriptor must still match this RPC's request.
		if actual := request.protobufMessage().ProtoReflect().Descriptor().FullName(); string(actual) != binding.spec.InputType {
			return []reflect.Value{responseValue, reflect.ValueOf(fmt.Errorf("nico.grpc.%s: request must be %s, got %s", binding.spec.Name, binding.spec.InputType, actual))}
		}
		response, err := m.executeMethod(
			args[0].Interface().(workflow.Context), binding, request,
			args[2].String(), args[3].Interface().(starlark.Value),
		)
		if err != nil {
			errorValue = reflect.ValueOf(err)
		} else {
			responseValue = reflect.ValueOf(response)
		}
		return []reflect.Value{responseValue, errorValue}
	}).Interface()
}

// executeMethod crosses the activity boundary using serialized fields rather
// than wrapper objects, preserving activity-side secret resolution.
func (m *Module) executeMethod(ctx workflow.Context, binding methodBinding, request typedMessage, dataHall string, retry starlark.Value) (typedMessage, error) {
	retryPolicy, err := NewRetryPolicyFromStarlark(retry)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("encode %s request: %w", binding.spec.InputType, err)
	}
	var requestFields map[string]any
	if decodeErr := json.Unmarshal(encoded, &requestFields); decodeErr != nil {
		return nil, fmt.Errorf("decode %s request fields: %w", binding.spec.InputType, decodeErr)
	}
	secretNames, err := secretNamesFromRequest(requestFields)
	if err != nil {
		return nil, err
	}
	if len(secretNames) > 0 {
		ctx = secrets.Provide(ctx, secretNames)
	}
	var executionOptions []temporalutil.ActivityOption
	if retryPolicy != nil {
		executionOptions = append(executionOptions, temporalutil.WithActivityRetryPolicy(retryPolicy.AsTemporalPolicy()))
	}
	result, err := binding.execute(ctx, activityRequest{DataHall: dataHall, Request: requestFields}, executionOptions...).Get(ctx)
	if err != nil {
		return nil, err
	}
	response := binding.spec.NewResponse()
	if err := protojson.Unmarshal(result.Response, response); err != nil {
		return nil, fmt.Errorf("decode %s response: %w", binding.spec.OutputType, err)
	}
	return m.messages.wrap(response), nil
}

func invoke(ctx context.Context, client RPCClient, spec MethodSpec, requestTimeout time.Duration, args activityRequest) (*activityResponse, error) {
	requestValues, expandErr := expandSecretPlaceholders(ctx, args.Request)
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
