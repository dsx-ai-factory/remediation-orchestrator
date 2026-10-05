// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package agentrelay

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// NICoGRPCConfig keeps the upstream target and identity in Agent-owned configuration
// so relay callers cannot select either one.
type NICoGRPCConfig struct {
	Address        string
	TLSServerName  string
	ClientCertPath string
	ClientKeyPath  string
	RootCAPath     string
}

// DialNICoGRPC creates the Agent-owned mTLS connection to local NICo. The client
// certificate is loaded for each handshake so certificate rotation does not
// require an Agent restart.
func DialNICoGRPC(cfg NICoGRPCConfig) (*grpc.ClientConn, error) {
	missing := make([]string, 0, 5)
	fields := []struct {
		name  string
		value string
	}{
		{name: "address", value: cfg.Address},
		{name: "TLS server name", value: cfg.TLSServerName},
		{name: "client cert path", value: cfg.ClientCertPath},
		{name: "client key path", value: cfg.ClientKeyPath},
		{name: "root CA path", value: cfg.RootCAPath},
	}
	for _, field := range fields {
		if field.value == "" {
			missing = append(missing, field.name)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("nico gRPC configuration missing: %s", strings.Join(missing, ", "))
	}
	rootPEM, err := os.ReadFile(cfg.RootCAPath)
	if err != nil {
		return nil, fmt.Errorf("read nico gRPC root CA at %s: %w", cfg.RootCAPath, err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(rootPEM) {
		return nil, fmt.Errorf("parse nico gRPC root CA at %s", cfg.RootCAPath)
	}

	tlsConfig := &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    roots,
		ServerName: cfg.TLSServerName,
		GetClientCertificate: func(_ *tls.CertificateRequestInfo) (*tls.Certificate, error) {
			certificate, loadErr := tls.LoadX509KeyPair(cfg.ClientCertPath, cfg.ClientKeyPath)
			if loadErr != nil {
				return nil, fmt.Errorf("load nico gRPC client cert/key: %w", loadErr)
			}
			return &certificate, nil
		},
	}
	connection, err := grpc.NewClient(cfg.Address, grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)))
	if err != nil {
		return nil, fmt.Errorf("dial nico gRPC at %s: %w", cfg.Address, err)
	}
	return connection, nil
}

// GRPCRelay adapts the inbound gRPC server stream to a transport-independent executor.
type GRPCRelay struct {
	executor *GRPCExecutor
	logger   *slog.Logger
	metrics  *Metrics
}

// NewGRPCRelay creates the inbound gRPC adapter for a NICo gRPC executor.
func NewGRPCRelay(executor *GRPCExecutor, logger *slog.Logger, metrics *Metrics) (*GRPCRelay, error) {
	if executor == nil {
		return nil, errors.New("gRPC executor is required")
	}
	if logger == nil {
		return nil, errors.New("logger is required")
	}
	if metrics == nil {
		return nil, errors.New("metrics are required")
	}
	return &GRPCRelay{executor: executor, logger: logger, metrics: metrics}, nil
}

// ServerOptions avoids generated NICo handlers in the Agent. The unknown-service
// hook and raw codec preserve payload compatibility, while the generated service
// descriptor lets the relay reject streaming methods before contacting NICo.
func (r *GRPCRelay) ServerOptions() []grpc.ServerOption {
	return []grpc.ServerOption{
		grpc.ForceServerCodec(rawCodec{}),
		grpc.UnknownServiceHandler(r.handle),
	}
}

func (r *GRPCRelay) handle(_ any, downstream grpc.ServerStream) (relayErr error) {
	started := time.Now()
	method, ok := grpc.MethodFromServerStream(downstream)
	requestID := incomingRequestID(downstream.Context())
	defer func() {
		duration := time.Since(started)
		operation := "unsupported"
		if _, supported := unaryForgeMethods[method]; supported {
			operation = method
		}
		grpcStatus := status.Code(relayErr).String()
		r.logger.InfoContext(downstream.Context(), "gRPC relay request completed",
			slog.String("request_id", boundedLogValue(requestID)),
			slog.String("nico_method", boundedLogValue(method)),
			slog.String("status_code", grpcStatus),
			slog.Duration("duration", duration),
		)
		r.metrics.observeDownstreamRequest(downstream.Context(), protocolGRPC, operation, grpcStatus, duration)
	}()
	if !ok {
		return status.Errorf(codes.Unimplemented, "unsupported gRPC method %q", method)
	}
	if err := r.executor.validateMethod(method); err != nil {
		return err
	}

	var request []byte
	if err := downstream.RecvMsg(&request); err != nil {
		return err
	}

	response, err := r.executor.ExecuteUnary(downstream.Context(), GRPCRequest{
		Method:    method,
		RequestID: requestID,
		Payload:   request,
	})
	downstream.SetTrailer(response.Trailer)
	if len(response.Header) > 0 {
		if headerErr := downstream.SendHeader(response.Header); headerErr != nil {
			return headerErr
		}
	}
	if err != nil {
		return err
	}
	return downstream.SendMsg(&response.Payload)
}

func incomingRequestID(ctx context.Context) string {
	incoming, _ := metadata.FromIncomingContext(ctx)
	requestIDs := incoming.Get("x-request-id")
	if len(requestIDs) == 0 {
		return ""
	}
	return requestIDs[0]
}
