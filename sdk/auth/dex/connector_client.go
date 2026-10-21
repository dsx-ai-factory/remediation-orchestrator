// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package dex

import (
	"context"
	"fmt"

	dexapi "github.com/dexidp/dex/api/v2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type Connector struct {
	ID   string
	Name string
	Type string
}

type ConnectorClient struct {
	client dexapi.DexClient
	conn   *grpc.ClientConn
}

func NewConnectorClient(ctx context.Context, grpcAddr string) (*ConnectorClient, error) {
	conn, err := grpc.NewClient(grpcAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("dialing dex gRPC at %s: %w", grpcAddr, err)
	}
	return &ConnectorClient{
		client: dexapi.NewDexClient(conn),
		conn:   conn,
	}, nil
}

func (c *ConnectorClient) ListConnectors(ctx context.Context) ([]Connector, error) {
	resp, err := c.client.ListConnectors(ctx, &dexapi.ListConnectorReq{})
	if err != nil {
		return nil, fmt.Errorf("listing connectors: %w", err)
	}
	connectors := make([]Connector, len(resp.Connectors))
	for i, c := range resp.Connectors {
		connectors[i] = Connector{
			ID:   c.Id,
			Name: c.Name,
			Type: c.Type,
		}
	}
	return connectors, nil
}

func (c *ConnectorClient) Close() error {
	return c.conn.Close()
}
