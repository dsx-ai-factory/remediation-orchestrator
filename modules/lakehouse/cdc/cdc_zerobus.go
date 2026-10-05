// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package cdc

// cdc_zerobus.go — thin wrapper over the Databricks Zerobus Go SDK, used by the
// CDC applier to write change rows into Delta. Re-implemented on the main base
// (main only ships the REST client, zerobusRESTClient); modeled on the SDK usage
// from branch hy.ld02-parallel-ingest@56d0312c0 but not cherry-picked.
//
// Records are JSON strings (RecordTypeJson). The SDK owns auth (client
// credentials) and batching/back-pressure/retry internally; the applier opens
// one stream per Delta table, calls IngestRecordOffset per row, then Flush.
//
// NOTE: the SDK is cgo-backed; Close() must be called to free the native handle.

import (
	"fmt"
	"log/slog"

	zerobus "github.com/databricks/zerobus-sdk/go"
)

// zerobusClient holds the SDK handle and the credentials/config needed to open
// per-table streams. Reuses the module's existing databricksConfig.
type zerobusClient struct {
	sdk          *zerobus.ZerobusSdk
	cfg          databricksConfig
	clientSecret string
	logger       *slog.Logger
}

func newZerobusClient(cfg databricksConfig, clientSecret string, logger *slog.Logger) (*zerobusClient, error) {
	if cfg.ZerobusEndpoint == "" {
		return nil, fmt.Errorf("zerobus_endpoint is required for the CDC applier")
	}
	if cfg.DatabricksWorkspace == "" {
		return nil, fmt.Errorf("databricks_workspace_url is required")
	}
	if cfg.DatabricksClientID == "" || clientSecret == "" {
		return nil, fmt.Errorf("databricks_client_id and databricks_client_secret are required")
	}
	sdk, err := zerobus.NewZerobusSdk(cfg.ZerobusEndpoint, cfg.DatabricksWorkspace)
	if err != nil {
		return nil, fmt.Errorf("create Zerobus SDK: %w", err)
	}
	return &zerobusClient{
		sdk:          sdk,
		cfg:          cfg,
		clientSecret: clientSecret,
		logger:       logger,
	}, nil
}

// Close releases the underlying cgo SDK handle. Safe to call once.
func (z *zerobusClient) Close() {
	if z.sdk != nil {
		z.sdk.Free()
		z.sdk = nil
	}
}

// OpenStream opens a JSON-record write stream for catalog.schema.<table>.
// Records passed to the returned stream's IngestRecordOffset must be JSON
// strings (passing []byte dispatches to the proto path and fails).
func (z *zerobusClient) OpenStream(table string) (*zerobus.ZerobusStream, error) {
	fullTable := fmt.Sprintf("%s.%s.%s", z.cfg.DatabricksCatalog, z.cfg.DatabricksSchema, table)
	opts := zerobus.DefaultStreamConfigurationOptions()
	opts.RecordType = zerobus.RecordTypeJson
	stream, err := z.sdk.CreateStream(
		zerobus.TableProperties{TableName: fullTable},
		z.cfg.DatabricksClientID, z.clientSecret, opts,
	)
	if err != nil {
		return nil, fmt.Errorf("open Zerobus stream for %s: %w", fullTable, err)
	}
	return stream, nil
}
