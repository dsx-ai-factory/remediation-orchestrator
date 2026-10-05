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
	"log/slog"
	"net"
	"time"

	"google.golang.org/grpc"

	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/callhome/v1"
)

// SessionRepository provides the durable lease operations shared by the
// connection server and request dispatcher.
type SessionRepository interface {
	SessionStore
	SessionLookup
}

// RuntimeConfig contains the authenticated dependencies needed to expose the
// Agent and replica services and route workflow requests through them.
type RuntimeConfig struct {
	Store                 SessionRepository
	IdentityResolver      IdentityResolver
	ReplicaClientResolver ReplicaClientResolver
	ReplicaAuthorizer     ReplicaAuthorizer
	ReplicaID             string
	HeartbeatInterval     time.Duration
	LeaseDuration         time.Duration
	OperationTimeout      time.Duration
	Logger                *slog.Logger
}

// Validate rejects incomplete runtime wiring before either gRPC service is
// registered. Authentication is required rather than supplied by a fallback.
func (c RuntimeConfig) Validate() error {
	switch {
	case c.Store == nil:
		return errors.New("agent session repository is required")
	case c.IdentityResolver == nil:
		return errors.New("Agent identity resolver is required")
	case c.ReplicaClientResolver == nil:
		return errors.New("Maestro replica client resolver is required")
	case c.ReplicaAuthorizer == nil:
		return errors.New("Maestro replica authorizer is required")
	case c.ReplicaID == "":
		return errors.New("Maestro replica ID is required")
	case c.Logger == nil:
		return errors.New("logger is required")
	default:
		return nil
	}
}

// Runtime owns the process-local stream registry and the services that share
// it. The database contains only renewable ownership leases; live streams stay
// in the replica that accepted them.
type Runtime struct {
	dispatcher    *Dispatcher
	agentServer   *Server
	replicaServer *ReplicaServer
}

// NewRuntime constructs the complete call-home routing graph without opening
// a listener. The caller remains responsible for listener TLS and lifecycle.
func NewRuntime(config RuntimeConfig) (*Runtime, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}

	registry := NewRegistry()
	forwarder, err := NewGRPCReplicaForwarder(config.ReplicaClientResolver)
	if err != nil {
		return nil, err
	}
	dispatcher, err := NewDispatcher(DispatcherConfig{
		Store:          config.Store,
		Registry:       registry,
		Forwarder:      forwarder,
		ReplicaID:      config.ReplicaID,
		DefaultTimeout: config.OperationTimeout,
	})
	if err != nil {
		return nil, err
	}
	agentServer, err := NewServer(ServerConfig{
		Store:             config.Store,
		IdentityResolver:  config.IdentityResolver,
		Registry:          registry,
		ReplicaID:         config.ReplicaID,
		HeartbeatInterval: config.HeartbeatInterval,
		LeaseDuration:     config.LeaseDuration,
		Logger:            config.Logger,
	})
	if err != nil {
		return nil, err
	}
	replicaServer, err := newReplicaServer(ReplicaServerConfig{
		Dispatcher: dispatcher,
		Authorizer: config.ReplicaAuthorizer,
	})
	if err != nil {
		return nil, err
	}
	return &Runtime{
		dispatcher:    dispatcher,
		agentServer:   agentServer,
		replicaServer: replicaServer,
	}, nil
}

// RegisterServices adds both call-home services to one authenticated gRPC
// server so their transport security policy cannot diverge accidentally.
func (r *Runtime) RegisterServices(server *grpc.Server) {
	callhomev1.RegisterAgentCallHomeServer(server, r.agentServer)
	callhomev1.RegisterMaestroReplicaRelayServer(server, r.replicaServer)
}

// REST sends one REST operation to the Agent currently registered for key.
func (r *Runtime) REST(ctx context.Context, key SessionKey, request *callhomev1.RestRequest) (*callhomev1.RestResponse, error) {
	return r.dispatcher.REST(ctx, key, request)
}

// GRPC sends one unary gRPC operation to the Agent currently registered for key.
func (r *Runtime) GRPC(ctx context.Context, key SessionKey, request *callhomev1.GrpcRequest) (*callhomev1.GrpcResponse, error) {
	return r.dispatcher.GRPC(ctx, key, request)
}

// OpenTunnel opens an Agent-side TCP connection through the current session.
func (r *Runtime) OpenTunnel(ctx context.Context, key SessionKey, target string) (net.Conn, error) {
	return r.dispatcher.OpenTunnel(ctx, key, target)
}
