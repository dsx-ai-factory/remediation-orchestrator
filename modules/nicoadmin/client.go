// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nicoadmin

import (
	"context"
	"sync"

	"google.golang.org/grpc"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/agentrelay"
)

// client opens its connection on the first activity, not during module loading.
// Client certificates are re-read on every TLS handshake for rotation.
type client struct {
	config DataHallConfig
	mu     sync.Mutex
	conn   *grpc.ClientConn
}

func (c *client) connection() (*grpc.ClientConn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != nil {
		return c.conn, nil
	}
	var err error
	c.conn, err = agentrelay.DialNICoGRPC(agentrelay.NICoGRPCConfig{
		Address:        c.config.AdminGRPCAddr,
		TLSServerName:  c.config.AdminGRPCAuthority,
		ClientCertPath: c.config.AdminClientCertPath,
		ClientKeyPath:  c.config.AdminClientKeyPath,
		RootCAPath:     c.config.AdminRootCAPath,
	})
	return c.conn, err
}

func (c *client) Invoke(ctx context.Context, method string, request, response any, opts ...grpc.CallOption) error {
	conn, err := c.connection()
	if err != nil {
		return err
	}
	return conn.Invoke(ctx, method, request, response, opts...)
}

func (c *client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return nil
	}
	return c.conn.Close()
}
