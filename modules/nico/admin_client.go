// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"sort"
	"sync"

	"go.temporal.io/sdk/temporal"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
)

// adminClient wraps a per-data-hall mTLS gRPC connection to either the local
// Agent or carbide-api's admin surface. The connection is established lazily on
// first use so the module constructor never reads files or dials the network.
// Certs are re-read on each TLS handshake so rotation is picked up without a
// restart.
type adminClient struct {
	mu      sync.Mutex
	conn    *grpc.ClientConn
	rpc     grpc.ClientConnInterface
	forge   nicopb.ForgeClient
	connect func() (*grpc.ClientConn, nicopb.ForgeClient, error)
}

func newAdminClient(cfg *resolvedGRPCConfig) *adminClient {
	return &adminClient{
		connect: makeAdminConnector(cfg),
	}
}

func newCallHomeAdminClient(dispatcher CallHomeDispatcher, cluster string) *adminClient {
	rpc := &callHomeGRPCClient{dispatcher: dispatcher, cluster: cluster}
	return &adminClient{rpc: rpc, forge: nicopb.NewForgeClient(rpc)}
}

func makeAdminConnector(cfg *resolvedGRPCConfig) func() (*grpc.ClientConn, nicopb.ForgeClient, error) {
	return func() (*grpc.ClientConn, nicopb.ForgeClient, error) {
		rootPEM, err := os.ReadFile(cfg.RootCAPath)
		if err != nil {
			return nil, nil, fmt.Errorf("read admin root CA at %s: %w", cfg.RootCAPath, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(rootPEM) {
			return nil, nil, fmt.Errorf("parse admin root CA at %s", cfg.RootCAPath)
		}

		tlsCfg := &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    pool,
			ServerName: cfg.GRPCAuthority,
			GetClientCertificate: func(_ *tls.CertificateRequestInfo) (*tls.Certificate, error) {
				c, loadErr := tls.LoadX509KeyPair(cfg.ClientCertPath, cfg.ClientKeyPath)
				if loadErr != nil {
					return nil, fmt.Errorf("load admin client cert/key: %w", loadErr)
				}
				return &c, nil
			},
		}

		conn, err := grpc.NewClient(cfg.GRPCAddr,
			grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)))
		if err != nil {
			return nil, nil, fmt.Errorf("dial admin gRPC at %s: %w", cfg.GRPCAddr, err)
		}

		return conn, nicopb.NewForgeClient(conn), nil
	}
}

func (a *adminClient) init() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.forge != nil {
		return nil
	}
	conn, forge, err := a.connect()
	if err != nil {
		return err
	}
	a.conn = conn
	a.rpc = conn
	a.forge = forge
	return nil
}

// Invoke lets generated NICo bindings use the shared lazy gRPC connection.
func (a *adminClient) Invoke(ctx context.Context, method string, request, response any, opts ...grpc.CallOption) error {
	if err := a.init(); err != nil {
		return err
	}
	return a.rpc.Invoke(ctx, method, request, response, opts...)
}

// validPowerActions maps user-facing action strings to proto enum values.
var validPowerActions = map[string]nicopb.AdminPowerControlRequest_SystemPowerControl{
	"On":               nicopb.AdminPowerControlRequest_On,
	"GracefulShutdown": nicopb.AdminPowerControlRequest_GracefulShutdown,
	"ForceOff":         nicopb.AdminPowerControlRequest_ForceOff,
	"GracefulRestart":  nicopb.AdminPowerControlRequest_GracefulRestart,
	"ForceRestart":     nicopb.AdminPowerControlRequest_ForceRestart,
	"ACPowercycle":     nicopb.AdminPowerControlRequest_ACPowercycle,
}

// ValidPowerActionNames returns the list of accepted action strings.
func ValidPowerActionNames() []string {
	names := make([]string, 0, len(validPowerActions))
	for k := range validPowerActions {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// AdminPower sends a Redfish power action to the given machine.
func (a *adminClient) AdminPower(ctx context.Context, machineID, action string) error {
	protoAction, ok := validPowerActions[action]
	if !ok {
		return temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("unknown power action %q (valid: %v)", action, ValidPowerActionNames()),
			"invalid_input",
			nil,
		)
	}
	if err := a.init(); err != nil {
		return err
	}
	_, err := a.forge.AdminPowerControl(ctx, &nicopb.AdminPowerControlRequest{
		MachineId: &machineID,
		Action:    protoAction,
	})
	if err != nil {
		return fmt.Errorf("admin_power(%s, %s): %w", machineID, action, err)
	}
	return nil
}

func (a *adminClient) Close() error {
	if a == nil || a.conn == nil {
		return nil
	}
	return a.conn.Close()
}
