// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/agentrelay/callhome"
	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/sdk/agentrelay/callhome/v1"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// CallHomeDispatcher is the workflow-facing subset of the process call-home
// runtime. The runtime resolves the current owning replica for every request.
type CallHomeDispatcher interface {
	REST(context.Context, callhome.SessionKey, *callhomev1.RestRequest) (*callhomev1.RestResponse, error)
	GRPC(context.Context, callhome.SessionKey, *callhomev1.GrpcRequest) (*callhomev1.GrpcResponse, error)
	// OpenTunnel requires a context with a deadline; it bounds the tunnel's
	// whole lifetime, not just setup.
	OpenTunnel(context.Context, callhome.SessionKey, string) (net.Conn, error)
}

type unavailableCallHomeDispatcher struct{}

func (unavailableCallHomeDispatcher) REST(context.Context, callhome.SessionKey, *callhomev1.RestRequest) (*callhomev1.RestResponse, error) {
	return nil, errors.New("Agent call-home dispatcher is unavailable in metadata-only module construction")
}

func (unavailableCallHomeDispatcher) GRPC(context.Context, callhome.SessionKey, *callhomev1.GrpcRequest) (*callhomev1.GrpcResponse, error) {
	return nil, errors.New("Agent call-home dispatcher is unavailable in metadata-only module construction")
}

func (unavailableCallHomeDispatcher) OpenTunnel(context.Context, callhome.SessionKey, string) (net.Conn, error) {
	return nil, errors.New("Agent call-home dispatcher is unavailable in metadata-only module construction")
}

type callHomeRESTClient struct {
	dispatcher     CallHomeDispatcher
	cluster        string
	requestTimeout time.Duration
}

func (c *callHomeRESTClient) doJSON(
	ctx context.Context,
	method string,
	apiPath string,
	query url.Values,
	requestBody any,
	responseBody any,
	expectedStatus int,
) error {
	response, err := c.relay(ctx, method, apiPath, query, requestBody)
	if err != nil {
		return err
	}
	if response.StatusCode == http.StatusNotFound {
		return &notFoundError{msg: fmt.Sprintf("%s %s: status 404: %s", method, apiPath, truncate(response.BodyJSON, maxErrorResponseBodyBytes))}
	}
	if response.StatusCode == http.StatusConflict {
		return &conflictError{msg: fmt.Sprintf("%s %s: status 409: %s", method, apiPath, truncate(response.BodyJSON, maxErrorResponseBodyBytes))}
	}
	if response.StatusCode == http.StatusUnauthorized {
		return &unauthorizedError{msg: fmt.Sprintf("%s %s: status 401: %s", method, apiPath, truncate(response.BodyJSON, maxErrorResponseBodyBytes))}
	}
	if response.StatusCode == http.StatusForbidden {
		return &forbiddenError{msg: fmt.Sprintf("%s %s: status 403: %s", method, apiPath, truncate(response.BodyJSON, maxErrorResponseBodyBytes))}
	}
	if response.StatusCode != expectedStatus {
		return &httpResponseError{
			operation:  method + " " + apiPath,
			statusCode: response.StatusCode,
			body:       truncate(response.BodyJSON, maxErrorResponseBodyBytes),
		}
	}
	if responseBody == nil {
		return nil
	}
	if len(response.BodyJSON) == 0 {
		return fmt.Errorf("%s %s: empty response body", method, apiPath)
	}
	if err := json.Unmarshal(response.BodyJSON, responseBody); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

func (c *callHomeRESTClient) submitTaskRequest(ctx context.Context, operation, apiPath string, requestBody any) ([]string, error) {
	response, err := c.relay(ctx, http.MethodPatch, apiPath, nil, requestBody)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		return nil, &httpResponseError{operation: operation, statusCode: response.StatusCode, body: truncate(response.BodyJSON, maxErrorResponseBodyBytes)}
	}
	var result taskIDsResponse
	if err := json.Unmarshal(response.BodyJSON, &result); err != nil {
		return nil, &acceptedResponseError{msg: fmt.Sprintf("%s: decode HTTP 200 response: %v", operation, err)}
	}
	for i, id := range result.TaskIDs {
		if id == "" {
			return nil, &acceptedResponseError{msg: fmt.Sprintf("%s: NICo returned an empty task id at position %d", operation, i)}
		}
	}
	return result.TaskIDs, nil
}

func (c *callHomeRESTClient) relay(ctx context.Context, method, apiPath string, query url.Values, requestBody any) (*relayResponse, error) {
	requestCtx, cancel := context.WithTimeout(ctx, c.requestTimeout)
	defer cancel()

	key, err := callHomeSessionKey(requestCtx, c.cluster)
	if err != nil {
		return nil, &notSubmittedError{err: err}
	}
	var body []byte
	if requestBody != nil {
		body, err = json.Marshal(requestBody)
		if err != nil {
			return nil, fmt.Errorf("encode request: %w", err)
		}
	}
	callHomeQuery := make(map[string]*callhomev1.StringValues, len(query))
	for name, values := range query {
		callHomeQuery[name] = &callhomev1.StringValues{Values: append([]string(nil), values...)}
	}
	response, err := c.dispatcher.REST(requestCtx, key, &callhomev1.RestRequest{
		Method:   method,
		Path:     apiPath,
		Query:    callHomeQuery,
		BodyJson: body,
	})
	if err != nil {
		err = fmt.Errorf("dispatch REST request through Agent: %w", err)
		if errors.Is(err, callhome.ErrSessionNotFound) || errors.Is(err, callhome.ErrLocalSessionUnavailable) {
			// The dispatcher found no live Agent session, so nothing was sent.
			return nil, &notSubmittedError{err: err}
		}
		return nil, err
	}
	return &relayResponse{
		StatusCode:       int(response.GetStatusCode()),
		BodyJSON:         response.GetBodyJson(),
		PaginationHeader: response.GetPaginationHeader(),
	}, nil
}

type callHomeGRPCClient struct {
	dispatcher CallHomeDispatcher
	cluster    string
}

// Invoke implements grpc.ClientConnInterface for generated unary NICo clients.
func (c *callHomeGRPCClient) Invoke(ctx context.Context, method string, request, response any, opts ...grpc.CallOption) error {
	key, err := callHomeSessionKey(ctx, c.cluster)
	if err != nil {
		return err
	}
	requestMessage, ok := request.(proto.Message)
	if !ok {
		return fmt.Errorf("gRPC request for %s is not a protobuf message", method)
	}
	responseMessage, ok := response.(proto.Message)
	if !ok {
		return fmt.Errorf("gRPC response for %s is not a protobuf message", method)
	}
	payload, err := proto.Marshal(requestMessage)
	if err != nil {
		return fmt.Errorf("marshal gRPC request for %s: %w", method, err)
	}
	result, err := c.dispatcher.GRPC(ctx, key, &callhomev1.GrpcRequest{Method: method, Payload: payload})
	if err != nil {
		return fmt.Errorf("dispatch gRPC request through Agent: %w", err)
	}
	applyCallHomeMetadata(opts, result.GetHeaders(), result.GetTrailers())
	if code := codes.Code(result.GetStatusCode()); code != codes.OK {
		return status.Error(code, result.GetStatusMessage())
	}
	if err := proto.Unmarshal(result.GetPayload(), responseMessage); err != nil {
		return fmt.Errorf("unmarshal gRPC response for %s: %w", method, err)
	}
	return nil
}

func (c *callHomeGRPCClient) NewStream(context.Context, *grpc.StreamDesc, string, ...grpc.CallOption) (grpc.ClientStream, error) {
	return nil, status.Error(codes.Unimplemented, "Agent call-home supports unary NICo gRPC requests only")
}

// callHomeSessionKey addresses an Agent call-home session by tenant and data
// hall cluster label. The session protocol's SiteID field carries that cluster
// label.
func callHomeSessionKey(ctx context.Context, cluster string) (callhome.SessionKey, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContext(ctx)
	if tenantUUID == nil {
		return callhome.SessionKey{}, errors.New("Agent call-home requires a tenant UUID in the request context")
	}
	return callhome.SessionKey{TenantUUID: *tenantUUID, SiteID: cluster}, nil
}

func applyCallHomeMetadata(opts []grpc.CallOption, headers, trailers []*callhomev1.MetadataEntry) {
	headerMD := callHomeMetadata(headers)
	trailerMD := callHomeMetadata(trailers)
	for _, option := range opts {
		switch value := option.(type) {
		case grpc.HeaderCallOption:
			*value.HeaderAddr = headerMD
		case grpc.TrailerCallOption:
			*value.TrailerAddr = trailerMD
		}
	}
}

func callHomeMetadata(entries []*callhomev1.MetadataEntry) metadata.MD {
	result := make(metadata.MD, len(entries))
	for _, entry := range entries {
		values := make([]string, len(entry.GetValues()))
		for i, value := range entry.GetValues() {
			values[i] = string(value)
		}
		result[entry.GetName()] = values
	}
	return result
}

var _ grpc.ClientConnInterface = (*callHomeGRPCClient)(nil)
