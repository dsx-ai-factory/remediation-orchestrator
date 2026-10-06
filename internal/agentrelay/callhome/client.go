// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package callhome

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay"
	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/callhome/v1"
)

type restExecutor interface {
	Execute(context.Context, agentrelay.RESTRequest) (agentrelay.RESTResponse, error)
}

type grpcExecutor interface {
	ExecuteUnary(context.Context, agentrelay.GRPCRequest) (agentrelay.GRPCResponse, error)
}

type tunnelDialer interface {
	DialCallHome(context.Context, string, agentrelay.CallHomeTunnelStream) error
}

// ClientConfig identifies an Agent and the local executors exposed through its
// outbound call-home connection.
type ClientConfig struct {
	API             callhomev1.AgentCallHomeClient
	SiteID          string
	AgentInstanceID string
	REST            restExecutor
	GRPC            grpcExecutor
	Tunnel          tunnelDialer
	InitialBackoff  time.Duration
	MaxBackoff      time.Duration
	Logger          *slog.Logger
}

// Validate rejects configurations that cannot establish a complete session.
func (c ClientConfig) Validate() error {
	switch {
	case c.API == nil:
		return errors.New("Maestro call-home API is required")
	case c.SiteID == "":
		return errors.New("site ID is required")
	case c.AgentInstanceID == "":
		return errors.New("Agent instance ID is required")
	case c.REST == nil:
		return errors.New("REST executor is required")
	case c.GRPC == nil:
		return errors.New("gRPC executor is required")
	case c.InitialBackoff <= 0:
		return errors.New("initial reconnect backoff must be positive")
	case c.MaxBackoff < c.InitialBackoff:
		return errors.New("maximum reconnect backoff must not be less than the initial backoff")
	case c.Logger == nil:
		return errors.New("logger is required")
	default:
		return nil
	}
}

// Client maintains the Agent-owned connection to Remediation Orchestrator.
type Client struct {
	api             callhomev1.AgentCallHomeClient
	siteID          string
	agentInstanceID string
	rest            restExecutor
	grpc            grpcExecutor
	tunnel          tunnelDialer
	initialBackoff  time.Duration
	maxBackoff      time.Duration
	logger          *slog.Logger
}

// NewClient validates and constructs an outbound call-home client.
func NewClient(config ClientConfig) (*Client, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	return &Client{
		api:             config.API,
		siteID:          config.SiteID,
		agentInstanceID: config.AgentInstanceID,
		rest:            config.REST,
		grpc:            config.GRPC,
		tunnel:          config.Tunnel,
		initialBackoff:  config.InitialBackoff,
		maxBackoff:      config.MaxBackoff,
		logger:          config.Logger,
	}, nil
}

// Run reconnects until ctx is canceled. A session resets the backoff only
// after Remediation Orchestrator acknowledges a heartbeat, proving the connection remained
// healthy beyond registration.
func (c *Client) Run(ctx context.Context) error {
	backoff := c.initialBackoff
	for {
		healthy, err := c.runSession(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			c.logger.Warn("Agent call-home session ended", slog.Any("error", err), slog.Duration("reconnect_backoff", backoff))
		}
		if healthy {
			backoff = c.initialBackoff
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return nil
		case <-timer.C:
		}
		if backoff >= c.maxBackoff/2 {
			backoff = c.maxBackoff
		} else {
			backoff *= 2
		}
	}
}

type synchronizedAgentSender struct {
	stream callhomev1.AgentCallHome_ConnectClient
	mu     sync.Mutex
}

func (s *synchronizedAgentSender) Send(message *callhomev1.AgentMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stream.Send(message)
}

func (c *Client) runSession(ctx context.Context) (bool, error) {
	sessionCtx, cancelSession := context.WithCancel(ctx)
	defer cancelSession()
	stream, err := c.api.Connect(sessionCtx)
	if err != nil {
		return false, fmt.Errorf("open Agent call-home stream: %w", err)
	}
	sender := &synchronizedAgentSender{stream: stream}
	capabilities := []callhomev1.Capability{
		callhomev1.Capability_CAPABILITY_REST,
		callhomev1.Capability_CAPABILITY_GRPC_UNARY,
	}
	if c.tunnel != nil {
		capabilities = append(capabilities, callhomev1.Capability_CAPABILITY_SSH_TUNNEL)
	}
	if sendErr := sender.Send(&callhomev1.AgentMessage{
		Payload: &callhomev1.AgentMessage_Register{Register: &callhomev1.RegisterAgent{
			SiteId:          c.siteID,
			AgentInstanceId: c.agentInstanceID,
			ProtocolVersion: protocolVersion,
			Capabilities:    capabilities,
		}},
	}); sendErr != nil {
		return false, fmt.Errorf("send Agent registration: %w", sendErr)
	}

	message, err := stream.Recv()
	if err != nil {
		return false, fmt.Errorf("receive Agent registration result: %w", err)
	}
	registration := message.GetRegistration()
	if registration == nil {
		return false, errors.New("Maestro did not send registration result first")
	}
	if rejection := registration.GetError(); rejection != nil {
		return false, fmt.Errorf("Maestro rejected Agent registration: %s", rejection.GetMessage())
	}
	accepted := registration.GetAccepted()
	if accepted == nil || accepted.GetSessionId() == "" {
		return false, errors.New("Maestro sent an incomplete registration acceptance")
	}
	if accepted.GetProtocolVersion() != protocolVersion {
		return false, fmt.Errorf("Maestro selected unsupported call-home protocol version %d", accepted.GetProtocolVersion())
	}
	heartbeatInterval := accepted.GetHeartbeatInterval()
	if heartbeatInterval == nil || heartbeatInterval.CheckValid() != nil || heartbeatInterval.AsDuration() <= 0 {
		return false, errors.New("Maestro sent an invalid heartbeat interval")
	}

	c.logger.Info("Agent call-home session registered", slog.String("site_id", c.siteID), slog.String("session_id", accepted.GetSessionId()))
	return c.serveSession(sessionCtx, cancelSession, accepted.GetSessionId(), heartbeatInterval.AsDuration(), stream, sender)
}

type inflightOperations struct {
	mu      sync.Mutex
	request map[string]context.CancelFunc
	tunnel  map[string]context.CancelFunc
}

func newInflightOperations() *inflightOperations {
	return &inflightOperations{
		request: make(map[string]context.CancelFunc),
		tunnel:  make(map[string]context.CancelFunc),
	}
}

func (o *inflightOperations) addRequest(id string, cancel context.CancelFunc) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, exists := o.request[id]; exists {
		return false
	}
	o.request[id] = cancel
	return true
}

func (o *inflightOperations) addTunnel(id string, cancel context.CancelFunc) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, exists := o.tunnel[id]; exists {
		return false
	}
	o.tunnel[id] = cancel
	return true
}

func (o *inflightOperations) finishRequest(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.request, id)
}

func (o *inflightOperations) finishTunnel(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.tunnel, id)
}

func (o *inflightOperations) cancelRequest(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if cancel := o.request[id]; cancel != nil {
		cancel()
	}
}

func (o *inflightOperations) cancelTunnel(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if cancel := o.tunnel[id]; cancel != nil {
		cancel()
	}
}

func (c *Client) serveSession(
	ctx context.Context,
	cancelSession context.CancelFunc,
	sessionID string,
	heartbeatInterval time.Duration,
	stream callhomev1.AgentCallHome_ConnectClient,
	sender *synchronizedAgentSender,
) (bool, error) {
	operations := newInflightOperations()
	healthy := false
	var workers sync.WaitGroup
	defer func() {
		cancelSession()
		workers.Wait()
	}()

	heartbeats := time.NewTicker(heartbeatInterval)
	defer heartbeats.Stop()
	var heartbeatSequence uint64
	received := make(chan struct {
		message *callhomev1.MaestroMessage
		err     error
	})
	go func() {
		for {
			message, err := stream.Recv()
			select {
			case received <- struct {
				message *callhomev1.MaestroMessage
				err     error
			}{message: message, err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return healthy, ctx.Err()
		case <-heartbeats.C:
			heartbeatSequence++
			if err := sender.Send(&callhomev1.AgentMessage{
				Payload: &callhomev1.AgentMessage_Heartbeat{Heartbeat: &callhomev1.AgentHeartbeat{
					Sequence: heartbeatSequence,
					SentAt:   timestamppb.Now(),
				}},
			}); err != nil {
				return healthy, fmt.Errorf("send Agent heartbeat: %w", err)
			}
		case incoming := <-received:
			if incoming.err != nil {
				return healthy, fmt.Errorf("receive Maestro call-home message: %w", incoming.err)
			}
			switch payload := incoming.message.GetPayload().(type) {
			case *callhomev1.MaestroMessage_HeartbeatAck:
				sequence := payload.HeartbeatAck.GetSequence()
				if sequence == 0 || sequence > heartbeatSequence {
					return healthy, errors.New("Maestro acknowledged an unsent heartbeat")
				}
				healthy = true
			case *callhomev1.MaestroMessage_Request:
				workers.Add(1)
				go func() {
					defer workers.Done()
					c.executeRelayRequest(ctx, payload.Request, operations, sender)
				}()
			case *callhomev1.MaestroMessage_Cancel:
				operations.cancelRequest(payload.Cancel.GetRequestId())
			case *callhomev1.MaestroMessage_OpenTunnel:
				workers.Add(1)
				go func() {
					defer workers.Done()
					c.openTunnel(ctx, sessionID, payload.OpenTunnel, operations)
				}()
			case *callhomev1.MaestroMessage_CancelTunnel:
				operations.cancelTunnel(payload.CancelTunnel.GetTunnelId())
			default:
				return healthy, fmt.Errorf("unexpected Maestro message %T after registration", payload)
			}
		}
	}
}

func operationContext(parent context.Context, deadline *timestamppb.Timestamp) (context.Context, context.CancelFunc, error) {
	if deadline == nil || deadline.CheckValid() != nil {
		return nil, nil, errors.New("operation deadline is invalid")
	}
	if !deadline.AsTime().After(time.Now()) {
		return nil, nil, context.DeadlineExceeded
	}
	ctx, cancel := context.WithDeadline(parent, deadline.AsTime())
	return ctx, cancel, nil
}

func (c *Client) executeRelayRequest(parent context.Context, request *callhomev1.RelayRequest, operations *inflightOperations, sender *synchronizedAgentSender) {
	if request == nil || request.GetRequestId() == "" {
		c.sendRelayError(sender, "", callhomev1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "request ID is required", false)
		return
	}
	ctx, cancel, err := operationContext(parent, request.GetDeadline())
	if err != nil {
		c.sendRelayError(sender, request.GetRequestId(), errorCode(err), err.Error(), false)
		return
	}
	defer cancel()
	if !operations.addRequest(request.GetRequestId(), cancel) {
		c.sendRelayError(sender, request.GetRequestId(), callhomev1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "request ID is already in flight", false)
		return
	}
	defer operations.finishRequest(request.GetRequestId())

	response := &callhomev1.RelayResponse{RequestId: request.GetRequestId()}
	switch operation := request.GetOperation().(type) {
	case *callhomev1.RelayRequest_Rest:
		query := make(map[string][]string, len(operation.Rest.GetQuery()))
		for name, values := range operation.Rest.GetQuery() {
			query[name] = append([]string(nil), values.GetValues()...)
		}
		result, executeErr := c.rest.Execute(ctx, agentrelay.RESTRequest{
			RequestID: request.GetRequestId(),
			Method:    operation.Rest.GetMethod(),
			Path:      operation.Rest.GetPath(),
			Query:     query,
			BodyJSON:  operation.Rest.GetBodyJson(),
		})
		if executeErr != nil {
			response.Result = relayErrorResult(executeErr)
		} else {
			response.Result = &callhomev1.RelayResponse_Rest{Rest: &callhomev1.RestResponse{
				StatusCode: int32(result.StatusCode),
				BodyJson:   result.BodyJSON,
			}}
		}
	case *callhomev1.RelayRequest_Grpc:
		result, executeErr := c.grpc.ExecuteUnary(ctx, agentrelay.GRPCRequest{
			Method:    operation.Grpc.GetMethod(),
			RequestID: request.GetRequestId(),
			Payload:   operation.Grpc.GetPayload(),
		})
		upstreamStatus := status.Convert(executeErr)
		response.Result = &callhomev1.RelayResponse_Grpc{Grpc: &callhomev1.GrpcResponse{
			Payload:       result.Payload,
			Headers:       metadataEntries(result.Header),
			Trailers:      metadataEntries(result.Trailer),
			StatusCode:    int32(upstreamStatus.Code()),
			StatusMessage: upstreamStatus.Message(),
		}}
	default:
		response.Result = &callhomev1.RelayResponse_Error{Error: &callhomev1.RelayError{
			Code:    callhomev1.ErrorCode_ERROR_CODE_UNSUPPORTED_OPERATION,
			Message: "relay operation is required",
		}}
	}
	if err := sender.Send(&callhomev1.AgentMessage{
		Payload: &callhomev1.AgentMessage_Response{Response: response},
	}); err != nil {
		c.logger.Warn("failed to send Agent relay response", slog.String("request_id", request.GetRequestId()), slog.Any("error", err))
	}
}

func (c *Client) sendRelayError(sender *synchronizedAgentSender, requestID string, code callhomev1.ErrorCode, message string, retryable bool) {
	err := sender.Send(&callhomev1.AgentMessage{
		Payload: &callhomev1.AgentMessage_Response{Response: &callhomev1.RelayResponse{
			RequestId: requestID,
			Result: &callhomev1.RelayResponse_Error{Error: &callhomev1.RelayError{
				Code: code, Message: message, Retryable: retryable,
			}},
		}},
	})
	if err != nil {
		c.logger.Warn("failed to send Agent relay error", slog.String("request_id", requestID), slog.Any("error", err))
	}
}

func relayErrorResult(err error) *callhomev1.RelayResponse_Error {
	code := errorCode(err)
	retryable := code == callhomev1.ErrorCode_ERROR_CODE_UPSTREAM_UNAVAILABLE || code == callhomev1.ErrorCode_ERROR_CODE_INTERNAL
	return &callhomev1.RelayResponse_Error{Error: &callhomev1.RelayError{Code: code, Message: err.Error(), Retryable: retryable}}
}

func errorCode(err error) callhomev1.ErrorCode {
	var invalidRequest *agentrelay.InvalidRESTRequestError
	switch {
	case errors.Is(err, context.Canceled):
		return callhomev1.ErrorCode_ERROR_CODE_CANCELLED
	case errors.Is(err, context.DeadlineExceeded):
		return callhomev1.ErrorCode_ERROR_CODE_DEADLINE_EXCEEDED
	case errors.As(err, &invalidRequest), status.Code(err) == codes.InvalidArgument, status.Code(err) == codes.Unimplemented:
		return callhomev1.ErrorCode_ERROR_CODE_INVALID_REQUEST
	case status.Code(err) == codes.Unavailable:
		return callhomev1.ErrorCode_ERROR_CODE_UPSTREAM_UNAVAILABLE
	default:
		return callhomev1.ErrorCode_ERROR_CODE_UPSTREAM_ERROR
	}
}

func metadataEntries(values metadata.MD) []*callhomev1.MetadataEntry {
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	entries := make([]*callhomev1.MetadataEntry, 0, len(names))
	for _, name := range names {
		entry := &callhomev1.MetadataEntry{Name: name}
		for _, value := range values.Get(name) {
			entry.Values = append(entry.Values, []byte(value))
		}
		entries = append(entries, entry)
	}
	return entries
}

func (c *Client) openTunnel(parent context.Context, sessionID string, request *callhomev1.OpenTunnelRequest, operations *inflightOperations) {
	if request == nil || request.GetTunnelId() == "" {
		c.logger.Warn("ignored call-home tunnel without an ID")
		return
	}
	setupCtx, cancelSetup, err := operationContext(parent, request.GetDeadline())
	if err != nil {
		c.logger.Warn("ignored invalid call-home tunnel request", slog.String("tunnel_id", request.GetTunnelId()), slog.Any("error", err))
		return
	}
	defer cancelSetup()
	streamCtx, cancelStream := context.WithCancel(parent)
	defer cancelStream()
	if !operations.addTunnel(request.GetTunnelId(), cancelStream) {
		c.logger.Warn("ignored duplicate call-home tunnel request", slog.String("tunnel_id", request.GetTunnelId()))
		return
	}
	defer operations.finishTunnel(request.GetTunnelId())

	stream, err := c.api.Tunnel(streamCtx)
	if err != nil {
		c.logger.Warn("failed to open Agent tunnel stream", slog.String("tunnel_id", request.GetTunnelId()), slog.Any("error", err))
		return
	}
	defer stream.CloseSend()
	if sendErr := stream.Send(&callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_Attach{Attach: &callhomev1.TunnelAttach{
			SessionId: sessionID,
			TunnelId:  request.GetTunnelId(),
		}},
	}); sendErr != nil {
		c.logger.Warn("failed to attach Agent tunnel stream", slog.String("tunnel_id", request.GetTunnelId()), slog.Any("error", sendErr))
		return
	}
	accepted, err := receiveTunnelMessage(setupCtx, stream)
	if err != nil {
		c.logger.Warn("failed to receive Agent tunnel acceptance", slog.String("tunnel_id", request.GetTunnelId()), slog.Any("error", err))
		return
	}
	if accepted.GetAccepted().GetTunnelId() != request.GetTunnelId() {
		c.logger.Warn("Maestro accepted Agent tunnel with the wrong ID", slog.String("tunnel_id", request.GetTunnelId()))
		return
	}
	if c.tunnel == nil {
		_ = stream.Send(&callhomev1.TunnelMessage{Payload: &callhomev1.TunnelMessage_Error{Error: &callhomev1.RelayError{
			Code: callhomev1.ErrorCode_ERROR_CODE_UNSUPPORTED_OPERATION, Message: "SSH tunneling is disabled",
		}}})
		return
	}
	if err := c.tunnel.DialCallHome(setupCtx, request.GetTarget(), stream); err != nil && streamCtx.Err() == nil {
		c.logger.Warn("Agent call-home tunnel ended", slog.String("tunnel_id", request.GetTunnelId()), slog.Any("error", err))
	}
}

func receiveTunnelMessage(ctx context.Context, stream callhomev1.AgentCallHome_TunnelClient) (*callhomev1.TunnelMessage, error) {
	type result struct {
		message *callhomev1.TunnelMessage
		err     error
	}
	received := make(chan result, 1)
	go func() {
		message, err := stream.Recv()
		received <- result{message: message, err: err}
	}()
	select {
	case incoming := <-received:
		return incoming.message, incoming.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
