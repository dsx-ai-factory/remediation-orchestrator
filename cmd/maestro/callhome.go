// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package main

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strconv"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/dsx-ai-factory/remediation-orchestrator/config"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/callhome"
)

// maestroCallHomeServer keeps Agent and replica traffic under one mTLS and
// lifecycle boundary so their authentication and shutdown behavior cannot drift.
type maestroCallHomeServer struct {
	runtime  *callhome.Runtime
	server   *grpc.Server
	listener net.Listener
	resolver *callhome.TLSReplicaClientResolver
	logger   *slog.Logger

	closeOnce sync.Once
	closeErr  error
}

func newMaestroCallHomeServer(
	cfg *config.Config,
	pool *pgxpool.Pool,
	logger *slog.Logger,
) (*maestroCallHomeServer, error) {
	if err := validateAgentCallHomeConfig(cfg); err != nil {
		return nil, err
	}

	serverTLS, clientTLS, err := loadAgentCallHomeTLS(cfg)
	if err != nil {
		return nil, err
	}
	identityVerifier, err := callhome.NewTLSIdentityVerifier(cfg.AgentCallHomeTrustDomain)
	if err != nil {
		return nil, err
	}
	resolver, err := callhome.NewTLSReplicaClientResolver(callhome.ReplicaResolverConfig{
		DNSDomain: cfg.AgentCallHomeReplicaDNSDomain,
		Port:      uint16(cfg.AgentCallHomeListenPort),
		TLSConfig: clientTLS,
	})
	if err != nil {
		return nil, fmt.Errorf("create Agent call-home replica resolver: %w", err)
	}

	runtime, err := callhome.NewRuntime(callhome.RuntimeConfig{
		Store:                 callhome.NewPGSessionStore(pool),
		IdentityResolver:      identityVerifier,
		ReplicaClientResolver: resolver,
		ReplicaAuthorizer:     identityVerifier,
		ReplicaID:             cfg.AgentCallHomeReplicaID,
		HeartbeatInterval:     cfg.AgentCallHomeHeartbeatInterval,
		LeaseDuration:         cfg.AgentCallHomeLeaseDuration,
		OperationTimeout:      cfg.AgentCallHomeOperationTimeout,
		Logger:                logger,
	})
	if err != nil {
		_ = resolver.Close()
		return nil, fmt.Errorf("create Agent call-home runtime: %w", err)
	}

	listenAddress := net.JoinHostPort(cfg.AgentCallHomeListenAddress, strconv.Itoa(cfg.AgentCallHomeListenPort))
	listener, err := net.Listen("tcp", listenAddress)
	if err != nil {
		_ = resolver.Close()
		return nil, fmt.Errorf("listen for Agent call-home traffic on %s: %w", listenAddress, err)
	}
	server := grpc.NewServer(
		grpc.Creds(credentials.NewTLS(serverTLS)),
		grpc.StatsHandler(otelgrpc.NewServerHandler()),
	)
	runtime.RegisterServices(server)

	return &maestroCallHomeServer{
		runtime:  runtime,
		server:   server,
		listener: listener,
		resolver: resolver,
		logger:   logger,
	}, nil
}

func validateAgentCallHomeConfig(cfg *config.Config) error {
	if cfg == nil {
		return errors.New("Maestro configuration is required")
	}
	switch {
	case cfg.AgentCallHomeListenPort <= 0 || cfg.AgentCallHomeListenPort > 65535:
		return errors.New("Agent call-home listen port must be between 1 and 65535")
	case cfg.AgentCallHomeReplicaID == "":
		return errors.New("Agent call-home replica ID is required")
	case cfg.AgentCallHomeReplicaDNSDomain == "":
		return errors.New("Agent call-home replica DNS domain is required")
	case cfg.AgentCallHomeTrustDomain == "":
		return errors.New("Agent call-home trust domain is required")
	case cfg.AgentCallHomeTLSCertFile == "":
		return errors.New("Agent call-home TLS certificate file is required")
	case cfg.AgentCallHomeTLSKeyFile == "":
		return errors.New("Agent call-home TLS key file is required")
	case cfg.AgentCallHomeTLSCAFile == "":
		return errors.New("Agent call-home TLS CA file is required")
	default:
		return nil
	}
}

func loadAgentCallHomeTLS(cfg *config.Config) (*tls.Config, *tls.Config, error) {
	certificate, err := tls.LoadX509KeyPair(cfg.AgentCallHomeTLSCertFile, cfg.AgentCallHomeTLSKeyFile)
	if err != nil {
		return nil, nil, fmt.Errorf("load Agent call-home TLS certificate and key: %w", err)
	}
	caPEM, err := os.ReadFile(cfg.AgentCallHomeTLSCAFile)
	if err != nil {
		return nil, nil, fmt.Errorf("read Agent call-home TLS CA file: %w", err)
	}
	caPool := x509.NewCertPool()
	if !caPool.AppendCertsFromPEM(caPEM) {
		return nil, nil, fmt.Errorf("no valid certificates found in Agent call-home TLS CA file %s", cfg.AgentCallHomeTLSCAFile)
	}

	serverTLS := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{certificate},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    caPool,
	}
	clientTLS := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{certificate},
		RootCAs:      caPool,
		ServerName:   cfg.AgentCallHomeReplicaTLSName,
	}
	return serverTLS, clientTLS, nil
}

func (s *maestroCallHomeServer) Run() error {
	s.logger.Info("Agent call-home gRPC server listening", slog.String("address", s.listener.Addr().String()))
	if err := s.server.Serve(s.listener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		return fmt.Errorf("serve Agent call-home gRPC traffic: %w", err)
	}
	return nil
}

func (s *maestroCallHomeServer) Close() error {
	s.closeOnce.Do(func() {
		// Active call-home streams are expected to reconnect to another healthy
		// replica, so shutdown must not wait indefinitely for them to finish.
		s.server.Stop()
		listenerErr := s.listener.Close()
		if errors.Is(listenerErr, net.ErrClosed) {
			listenerErr = nil
		}
		s.closeErr = errors.Join(listenerErr, s.resolver.Close())
	})
	return s.closeErr
}
