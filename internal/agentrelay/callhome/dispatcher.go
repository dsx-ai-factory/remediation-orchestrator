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
	"net"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/callhome/v1"
)

// SessionLookup narrows ownership reads so dispatch does not depend on the
// write-capable session store.
type SessionLookup interface {
	Lookup(context.Context, uuid.UUID, string) (SessionLease, error)
}

// ReplicaForwarder prevents ownership routing from coupling the dispatcher to
// a particular inter-replica transport.
type ReplicaForwarder interface {
	Relay(context.Context, string, SessionKey, uuid.UUID, *callhomev1.RelayRequest) (*callhomev1.RelayResponse, error)
	OpenTunnel(context.Context, time.Time, string, SessionKey, uuid.UUID, string) (net.Conn, error)
}

// DispatcherConfig keeps durable ownership, process-local stream lookup, and
// remote forwarding together because one route must be selected atomically.
type DispatcherConfig struct {
	Store          SessionLookup
	Registry       *Registry
	Forwarder      ReplicaForwarder
	ReplicaID      string
	DefaultTimeout time.Duration
}

// Validate prevents ambiguous routing and unbounded operations before Agent
// traffic is accepted.
func (c DispatcherConfig) Validate() error {
	switch {
	case c.Store == nil:
		return errors.New("agent session lookup is required")
	case c.Registry == nil:
		return errors.New("local agent session registry is required")
	case c.Forwarder == nil:
		return errors.New("Maestro replica forwarder is required")
	case c.ReplicaID == "":
		return errors.New("Maestro replica ID is required")
	case c.DefaultTimeout <= 0:
		return errors.New("default Agent operation timeout must be positive")
	default:
		return nil
	}
}

// ErrLocalSessionUnavailable indicates that the database owner and local
// stream registry have not converged yet, usually during reconnect or expiry.
var ErrLocalSessionUnavailable = errors.New("local Agent session is unavailable")

var errTunnelSessionDeadlineRequired = errors.New("Agent tunnel requires a finite session deadline")

// ErrExpectedSessionMismatch means ownership changed after another replica
// selected a route but before the operation reached the former owner.
var ErrExpectedSessionMismatch = errors.New("Agent session ownership changed")

// ErrCapabilityUnavailable means the connected Agent did not register the
// operation type Remediation Orchestrator attempted to use.
var ErrCapabilityUnavailable = errors.New("Agent session does not support the requested capability")

// RelayError preserves Agent retry guidance separately from transport errors.
type RelayError struct {
	Code      callhomev1.ErrorCode
	Message   string
	Retryable bool
}

func (e *RelayError) Error() string { return e.Message }

// Dispatcher revalidates durable ownership before using process-local state so
// a stale route cannot reach an Agent session that reconnected elsewhere.
type Dispatcher struct {
	store          SessionLookup
	registry       *Registry
	forwarder      ReplicaForwarder
	replicaID      string
	defaultTimeout time.Duration
}

// NewDispatcher rejects incomplete routing state at startup rather than during
// an Agent operation.
func NewDispatcher(config DispatcherConfig) (*Dispatcher, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	return &Dispatcher{
		store:          config.Store,
		registry:       config.Registry,
		forwarder:      config.Forwarder,
		replicaID:      config.ReplicaID,
		defaultTimeout: config.DefaultTimeout,
	}, nil
}

// REST keeps Agent execution failures distinct from call-home transport errors.
func (d *Dispatcher) REST(ctx context.Context, key SessionKey, request *callhomev1.RestRequest) (*callhomev1.RestResponse, error) {
	if request == nil {
		return nil, errors.New("REST request is required")
	}
	response, err := d.dispatch(ctx, key, &callhomev1.RelayRequest{
		Operation: &callhomev1.RelayRequest_Rest{Rest: request},
	})
	if err != nil {
		return nil, err
	}
	if relayErr := response.GetError(); relayErr != nil {
		return nil, &RelayError{Code: relayErr.GetCode(), Message: relayErr.GetMessage(), Retryable: relayErr.GetRetryable()}
	}
	if response.GetRest() == nil {
		return nil, errors.New("Agent returned a non-REST response for a REST request")
	}
	return response.GetRest(), nil
}

// GRPC keeps Agent execution failures distinct from call-home transport errors.
func (d *Dispatcher) GRPC(ctx context.Context, key SessionKey, request *callhomev1.GrpcRequest) (*callhomev1.GrpcResponse, error) {
	if request == nil {
		return nil, errors.New("gRPC request is required")
	}
	response, err := d.dispatch(ctx, key, &callhomev1.RelayRequest{
		Operation: &callhomev1.RelayRequest_Grpc{Grpc: request},
	})
	if err != nil {
		return nil, err
	}
	if relayErr := response.GetError(); relayErr != nil {
		return nil, &RelayError{Code: relayErr.GetCode(), Message: relayErr.GetMessage(), Retryable: relayErr.GetRetryable()}
	}
	if response.GetGrpc() == nil {
		return nil, errors.New("Agent returned a non-gRPC response for a gRPC request")
	}
	return response.GetGrpc(), nil
}

// OpenTunnel exposes the reverse Agent-owned stream as net.Conn so existing SSH
// callers remain independent of the call-home transport.
func (d *Dispatcher) OpenTunnel(ctx context.Context, key SessionKey, target string) (net.Conn, error) {
	if target == "" {
		return nil, errors.New("tunnel target is required")
	}
	if _, ok := ctx.Deadline(); !ok {
		return nil, errTunnelSessionDeadlineRequired
	}
	setupCtx, cancelSetup := context.WithTimeout(ctx, d.defaultTimeout)
	defer cancelSetup()
	lease, session, err := d.resolveSession(setupCtx, key)
	if err != nil {
		return nil, err
	}
	tunnelID := uuid.NewString()
	deadline, _ := setupCtx.Deadline()
	if session == nil {
		connection, forwardErr := d.forwarder.OpenTunnel(ctx, deadline, lease.OwnerReplica, key, lease.SessionID, target)
		if forwardErr != nil {
			return nil, forwardErr
		}
		bindTunnelLifetime(ctx, connection)
		return connection, nil
	}
	if !session.supports(callhomev1.Capability_CAPABILITY_SSH_TUNNEL) {
		return nil, ErrCapabilityUnavailable
	}
	stream, pending, err := session.openTunnel(setupCtx, tunnelID, target, &callhomev1.OpenTunnelRequest{
		TunnelId: tunnelID,
		Target:   target,
		Deadline: timestamppb.New(deadline),
	})
	if err != nil {
		return nil, err
	}
	connection, err := newCallHomeTunnelConn(setupCtx, target, stream, pending.close)
	if err != nil {
		pending.close()
		return nil, err
	}
	bindTunnelLifetime(ctx, connection)
	return connection, nil
}

func bindTunnelLifetime(ctx context.Context, connection net.Conn) {
	go func() {
		if connectionWithDone, ok := connection.(interface{ Done() <-chan struct{} }); ok {
			select {
			case <-ctx.Done():
			case <-connectionWithDone.Done():
				return
			}
		} else {
			<-ctx.Done()
		}
		_ = connection.Close()
	}()
}

func (d *Dispatcher) dispatch(ctx context.Context, key SessionKey, request *callhomev1.RelayRequest) (*callhomev1.RelayResponse, error) {
	operationCtx, cancel := context.WithTimeout(ctx, d.defaultTimeout)
	defer cancel()
	lease, session, err := d.resolveSession(operationCtx, key)
	if err != nil {
		return nil, err
	}
	deadline, _ := operationCtx.Deadline()
	request.RequestId = uuid.NewString()
	request.Deadline = timestamppb.New(deadline)
	if session == nil {
		return d.forwarder.Relay(operationCtx, lease.OwnerReplica, key, lease.SessionID, request)
	}
	if !session.supports(relayCapability(request)) {
		return nil, ErrCapabilityUnavailable
	}
	return session.dispatch(operationCtx, request)
}

func relayCapability(request *callhomev1.RelayRequest) callhomev1.Capability {
	if request.GetRest() != nil {
		return callhomev1.Capability_CAPABILITY_REST
	}
	if request.GetGrpc() != nil {
		return callhomev1.Capability_CAPABILITY_GRPC_UNARY
	}
	return callhomev1.Capability_CAPABILITY_UNSPECIFIED
}

func (d *Dispatcher) resolveSession(ctx context.Context, key SessionKey) (SessionLease, *LocalSession, error) {
	lease, err := d.store.Lookup(ctx, key.TenantUUID, key.SiteID)
	if err != nil {
		return SessionLease{}, nil, fmt.Errorf("look up Agent session owner: %w", err)
	}
	if lease.OwnerReplica != d.replicaID {
		return lease, nil, nil
	}
	session, ok := d.registry.Lookup(key)
	if !ok || session.ID() != lease.SessionID {
		return SessionLease{}, nil, ErrLocalSessionUnavailable
	}
	return lease, session, nil
}

func (d *Dispatcher) expectedLocalSession(ctx context.Context, key SessionKey, expectedSessionID uuid.UUID) (*LocalSession, error) {
	lease, err := d.store.Lookup(ctx, key.TenantUUID, key.SiteID)
	if err != nil {
		return nil, fmt.Errorf("look up Agent session owner: %w", err)
	}
	if lease.OwnerReplica != d.replicaID || lease.SessionID != expectedSessionID {
		return nil, ErrExpectedSessionMismatch
	}
	session, ok := d.registry.Lookup(key)
	if !ok || session.ID() != expectedSessionID {
		return nil, ErrLocalSessionUnavailable
	}
	return session, nil
}

func (d *Dispatcher) dispatchExpected(
	ctx context.Context,
	key SessionKey,
	expectedSessionID uuid.UUID,
	request *callhomev1.RelayRequest,
) (*callhomev1.RelayResponse, error) {
	session, err := d.expectedLocalSession(ctx, key, expectedSessionID)
	if err != nil {
		return nil, err
	}
	if !session.supports(relayCapability(request)) {
		return nil, ErrCapabilityUnavailable
	}
	return session.dispatch(ctx, request)
}

func (d *Dispatcher) openTunnelExpected(
	ctx context.Context,
	key SessionKey,
	expectedSessionID uuid.UUID,
	target string,
	deadline time.Time,
) (net.Conn, error) {
	setupCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	session, err := d.expectedLocalSession(setupCtx, key, expectedSessionID)
	if err != nil {
		return nil, err
	}
	if !session.supports(callhomev1.Capability_CAPABILITY_SSH_TUNNEL) {
		return nil, ErrCapabilityUnavailable
	}
	tunnelID := uuid.NewString()
	stream, pending, err := session.openTunnel(setupCtx, tunnelID, target, &callhomev1.OpenTunnelRequest{
		TunnelId: tunnelID,
		Target:   target,
		Deadline: timestamppb.New(deadline),
	})
	if err != nil {
		return nil, err
	}
	connection, err := newCallHomeTunnelConn(setupCtx, target, stream, pending.close)
	if err != nil {
		pending.close()
		return nil, err
	}
	return connection, nil
}
