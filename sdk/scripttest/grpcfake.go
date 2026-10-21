// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scripttest

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	starlarkjson "github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/lib/json"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// grpcFake answers unary gRPC calls from a test's route table, converting
// each JSON response into the method's output message.
type grpcFake struct {
	server   *grpc.Server
	listener net.Listener
	attrs    starlark.StringDict

	// clientTLS reaches a tls=True fake. test.environment hands it to a
	// module that takes the fake through grpc_fakes.
	clientTLS *tls.Config

	mu     sync.Mutex
	routes map[string]*grpcRoute
}

// grpcRoute serves its responses in order and repeats the last.
type grpcRoute struct {
	method    protoreflect.MethodDescriptor
	responses []grpcResponse
	next      int
}

type grpcResponse struct {
	message proto.Message
	err     error
}

func (e *execution) grpcFake(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if e.loading != 0 {
		return nil, errors.New("create gRPC fakes inside test functions, not during module loading")
	}
	var routes *starlark.Dict
	var useTLS bool
	if err := starlark.UnpackArgs("test.grpc_fake", args, kwargs, "routes", &routes, "tls?", &useTLS); err != nil {
		return nil, err
	}
	fake := &grpcFake{routes: map[string]*grpcRoute{}, attrs: starlark.StringDict{}}
	for _, item := range routes.Items() {
		name, route, err := parseGRPCRoute(thread, item[0], item[1])
		if err != nil {
			return nil, fmt.Errorf("test.grpc_fake: %w", err)
		}
		fake.routes[name] = route
	}
	options := []grpc.ServerOption{grpc.UnknownServiceHandler(fake.handle)}
	if useTLS {
		serverCredentials, err := e.grpcFakeTLS(fake)
		if err != nil {
			return nil, fmt.Errorf("test.grpc_fake: %w", err)
		}
		options = append(options, grpc.Creds(serverCredentials))
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("test.grpc_fake: %w", err)
	}
	fake.listener = listener
	fake.attrs["address"] = starlark.String(listener.Addr().String())
	fake.server = grpc.NewServer(options...)
	go func() { _ = fake.server.Serve(listener) }()
	e.closers = append(e.closers, fake.server.Stop)
	return fake, nil
}

// grpcFakeTLS writes the CA, client certificate and key a client of a tls=True
// fake needs, keeps the same settings as the fake's clientTLS, and returns
// server credentials that require that certificate.
func (e *execution) grpcFakeTLS(fake *grpcFake) (credentials.TransportCredentials, error) {
	certificates, err := newMTLSCertificates("localhost")
	if err != nil {
		return nil, err
	}
	clientKey, err := x509.MarshalPKCS8PrivateKey(certificates.clientKey)
	if err != nil {
		return nil, err
	}
	directory, err := os.MkdirTemp(e.Directory, "grpc-fake-*")
	if err != nil {
		return nil, err
	}
	for name, block := range map[string]*pem.Block{
		"ca":          {Type: "CERTIFICATE", Bytes: certificates.caDER},
		"client_cert": {Type: "CERTIFICATE", Bytes: certificates.clientDER},
		"client_key":  {Type: "PRIVATE KEY", Bytes: clientKey},
	} {
		path := filepath.Join(directory, name+".pem")
		if err = os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
			return nil, err
		}
		fake.attrs[name+"_path"] = starlark.String(path)
	}
	ca, err := x509.ParseCertificate(certificates.caDER)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	fake.clientTLS = &tls.Config{
		RootCAs:      roots,
		Certificates: []tls.Certificate{{Certificate: [][]byte{certificates.clientDER}, PrivateKey: certificates.clientKey}},
		ServerName:   "localhost",
	}
	return credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{certificates.server}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots}), nil
}

// parseGRPCRoute reads a "/package.Service/Method" key and its responses. The
// method must be in the proto registry, so a misspelled name or a JSON field
// the output message lacks fails the test instead of the call.
func parseGRPCRoute(thread *starlark.Thread, keyValue, responsesValue starlark.Value) (string, *grpcRoute, error) {
	key, _ := starlark.AsString(keyValue)
	service, methodName, ok := strings.Cut(strings.TrimPrefix(key, "/"), "/")
	if !strings.HasPrefix(key, "/") || !ok || service == "" || methodName == "" {
		return "", nil, fmt.Errorf(`route %s must be "/package.Service/Method"`, keyValue)
	}
	descriptor, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(service))
	serviceDescriptor, isService := descriptor.(protoreflect.ServiceDescriptor)
	if err != nil || !isService {
		return "", nil, fmt.Errorf("route %q: no gRPC service %s", key, service)
	}
	method := serviceDescriptor.Methods().ByName(protoreflect.Name(methodName))
	if method == nil {
		return "", nil, fmt.Errorf("route %q: service %s has no method %s", key, service, methodName)
	}
	responses, ok := responsesValue.(*starlark.List)
	if !ok || responses.Len() == 0 {
		return "", nil, fmt.Errorf("route %q needs a list of responses", key)
	}
	route := &grpcRoute{method: method}
	for value := range responses.Elements() {
		response, err := parseGRPCResponse(thread, method, value)
		if err != nil {
			return "", nil, fmt.Errorf("route %q: %w", key, err)
		}
		route.responses = append(route.responses, response)
	}
	return key, route, nil
}

func parseGRPCResponse(thread *starlark.Thread, method protoreflect.MethodDescriptor, value starlark.Value) (grpcResponse, error) {
	fields, ok := value.(*starlark.Dict)
	if !ok {
		return grpcResponse{}, fmt.Errorf("responses must be dicts, got %s", value.Type())
	}
	var body, code, text starlark.Value
	for key, field := range fields.Entries() {
		switch key {
		case starlark.String("json"):
			body = field
		case starlark.String("code"):
			code = field
		case starlark.String("message"):
			text = field
		default:
			return grpcResponse{}, fmt.Errorf("unknown response field %s", key)
		}
	}
	if (body == nil) == (code == nil) {
		return grpcResponse{}, errors.New("a response has json or code, not both")
	}
	if code != nil {
		name, _ := starlark.AsString(code)
		message, _ := starlark.AsString(text)
		var parsed codes.Code
		if err := parsed.UnmarshalJSON([]byte(strconv.Quote(name))); err != nil || parsed == codes.OK {
			return grpcResponse{}, fmt.Errorf("code %s is not a gRPC error code name", code)
		}
		return grpcResponse{err: status.Error(parsed, message)}, nil
	}
	if text != nil {
		return grpcResponse{}, errors.New("message goes with code")
	}
	encoded, err := starlark.Call(thread, starlarkjson.Module.Members["encode"], starlark.Tuple{body}, nil)
	if err != nil {
		return grpcResponse{}, err
	}
	outputType, err := protoregistry.GlobalTypes.FindMessageByName(method.Output().FullName())
	if err != nil {
		return grpcResponse{}, err
	}
	message := outputType.New().Interface()
	if err := protojson.Unmarshal([]byte(encoded.(starlark.String)), message); err != nil {
		return grpcResponse{}, fmt.Errorf("json does not fit %s: %w", method.Output().FullName(), err)
	}
	return grpcResponse{message: message}, nil
}

func (f *grpcFake) handle(_ any, stream grpc.ServerStream) error {
	method, _ := grpc.MethodFromServerStream(stream)
	f.mu.Lock()
	route := f.routes[method]
	var response grpcResponse
	if route != nil {
		response = route.responses[route.next]
		if route.next < len(route.responses)-1 {
			route.next++
		}
	}
	f.mu.Unlock()
	if route == nil {
		return status.Errorf(codes.Unimplemented, "no route for %s", method)
	}
	inputType, err := protoregistry.GlobalTypes.FindMessageByName(route.method.Input().FullName())
	if err != nil {
		return status.Error(codes.Internal, err.Error())
	}
	if err := stream.RecvMsg(inputType.New().Interface()); err != nil {
		return err
	}
	if response.err != nil {
		return response.err
	}
	return stream.SendMsg(response.message)
}

func (f *grpcFake) String() string                           { return "<grpc fake " + f.listener.Addr().String() + ">" }
func (f *grpcFake) Type() string                             { return "grpc_fake" }
func (f *grpcFake) Freeze()                                  {}
func (f *grpcFake) Truth() starlark.Bool                     { return starlark.True }
func (f *grpcFake) Hash() (uint32, error)                    { return 0, errors.New("unhashable type: grpc_fake") }
func (f *grpcFake) Attr(name string) (starlark.Value, error) { return f.attrs[name], nil }
func (f *grpcFake) AttrNames() []string                      { return slices.Sorted(maps.Keys(f.attrs)) }
