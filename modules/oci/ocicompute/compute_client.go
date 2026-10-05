// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ocicompute

import (
	"context"
	"fmt"
	"sync"

	"github.com/oracle/oci-go-sdk/v65/core"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/oci"
)

type runtimeComputeClient struct {
	getClient func() (ComputeClient, error)
}

func newRuntimeComputeClient(config oci.BaseModuleConfig, endpointOverride string) ComputeClient {
	return &runtimeComputeClient{
		getClient: newComputeClientGetter(config, endpointOverride),
	}
}

func newComputeClientGetter(config oci.BaseModuleConfig, endpointOverride string) func() (ComputeClient, error) {
	var mu sync.Mutex
	var cachedClient ComputeClient

	return func() (ComputeClient, error) {
		mu.Lock()
		defer mu.Unlock()

		if cachedClient != nil {
			return cachedClient, nil
		}

		ociConfig, err := config.RequiredOCIConfig()
		if err != nil {
			return nil, fmt.Errorf("initialize OCI compute client: create OCI configuration provider: %w", err)
		}

		client, err := core.NewComputeClientWithConfigurationProvider(ociConfig)
		if err != nil {
			return nil, fmt.Errorf("initialize OCI compute client: create OCI compute client: %w", err)
		}
		if endpointOverride != "" {
			client.Host = endpointOverride
		}
		cachedClient = client
		return client, nil
	}
}

func (c *runtimeComputeClient) GetInstance(ctx context.Context, req core.GetInstanceRequest) (core.GetInstanceResponse, error) {
	client, err := c.getClient()
	if err != nil {
		return core.GetInstanceResponse{}, err
	}
	return client.GetInstance(ctx, req)
}

func (c *runtimeComputeClient) InstanceAction(ctx context.Context, req core.InstanceActionRequest) (core.InstanceActionResponse, error) {
	client, err := c.getClient()
	if err != nil {
		return core.InstanceActionResponse{}, err
	}
	return client.InstanceAction(ctx, req)
}

func (c *runtimeComputeClient) UpdateInstance(ctx context.Context, req core.UpdateInstanceRequest) (core.UpdateInstanceResponse, error) {
	client, err := c.getClient()
	if err != nil {
		return core.UpdateInstanceResponse{}, err
	}
	return client.UpdateInstance(ctx, req)
}

func (c *runtimeComputeClient) TerminateInstance(ctx context.Context, req core.TerminateInstanceRequest) (core.TerminateInstanceResponse, error) {
	client, err := c.getClient()
	if err != nil {
		return core.TerminateInstanceResponse{}, err
	}
	return client.TerminateInstance(ctx, req)
}

func (c *runtimeComputeClient) ListComputeHosts(ctx context.Context, req core.ListComputeHostsRequest) (core.ListComputeHostsResponse, error) {
	client, err := c.getClient()
	if err != nil {
		return core.ListComputeHostsResponse{}, err
	}
	return client.ListComputeHosts(ctx, req)
}

func (c *runtimeComputeClient) ListComputeGpuMemoryFabrics(ctx context.Context, req core.ListComputeGpuMemoryFabricsRequest) (core.ListComputeGpuMemoryFabricsResponse, error) {
	client, err := c.getClient()
	if err != nil {
		return core.ListComputeGpuMemoryFabricsResponse{}, err
	}
	return client.ListComputeGpuMemoryFabrics(ctx, req)
}

func (c *runtimeComputeClient) GetComputeGpuMemoryFabric(ctx context.Context, req core.GetComputeGpuMemoryFabricRequest) (core.GetComputeGpuMemoryFabricResponse, error) {
	client, err := c.getClient()
	if err != nil {
		return core.GetComputeGpuMemoryFabricResponse{}, err
	}
	return client.GetComputeGpuMemoryFabric(ctx, req)
}

func (c *runtimeComputeClient) UpdateComputeGpuMemoryFabric(ctx context.Context, req core.UpdateComputeGpuMemoryFabricRequest) (core.UpdateComputeGpuMemoryFabricResponse, error) {
	client, err := c.getClient()
	if err != nil {
		return core.UpdateComputeGpuMemoryFabricResponse{}, err
	}
	return client.UpdateComputeGpuMemoryFabric(ctx, req)
}

func (c *runtimeComputeClient) GetComputeGpuMemoryCluster(ctx context.Context, req core.GetComputeGpuMemoryClusterRequest) (core.GetComputeGpuMemoryClusterResponse, error) {
	client, err := c.getClient()
	if err != nil {
		return core.GetComputeGpuMemoryClusterResponse{}, err
	}
	return client.GetComputeGpuMemoryCluster(ctx, req)
}

func (c *runtimeComputeClient) UpdateComputeGpuMemoryCluster(ctx context.Context, req core.UpdateComputeGpuMemoryClusterRequest) (core.UpdateComputeGpuMemoryClusterResponse, error) {
	client, err := c.getClient()
	if err != nil {
		return core.UpdateComputeGpuMemoryClusterResponse{}, err
	}
	return client.UpdateComputeGpuMemoryCluster(ctx, req)
}

func (c *runtimeComputeClient) ListInstanceMaintenanceEvents(ctx context.Context, req core.ListInstanceMaintenanceEventsRequest) (core.ListInstanceMaintenanceEventsResponse, error) {
	client, err := c.getClient()
	if err != nil {
		return core.ListInstanceMaintenanceEventsResponse{}, err
	}
	return client.ListInstanceMaintenanceEvents(ctx, req)
}

func (c *runtimeComputeClient) GetInstanceMaintenanceEvent(ctx context.Context, req core.GetInstanceMaintenanceEventRequest) (core.GetInstanceMaintenanceEventResponse, error) {
	client, err := c.getClient()
	if err != nil {
		return core.GetInstanceMaintenanceEventResponse{}, err
	}
	return client.GetInstanceMaintenanceEvent(ctx, req)
}

func (c *runtimeComputeClient) UpdateInstanceMaintenanceEvent(ctx context.Context, req core.UpdateInstanceMaintenanceEventRequest) (core.UpdateInstanceMaintenanceEventResponse, error) {
	client, err := c.getClient()
	if err != nil {
		return core.UpdateInstanceMaintenanceEventResponse{}, err
	}
	return client.UpdateInstanceMaintenanceEvent(ctx, req)
}

func (c *runtimeComputeClient) ListFirmwareBundles(ctx context.Context, req core.ListFirmwareBundlesRequest) (core.ListFirmwareBundlesResponse, error) {
	client, err := c.getClient()
	if err != nil {
		return core.ListFirmwareBundlesResponse{}, err
	}
	return client.ListFirmwareBundles(ctx, req)
}

func (c *runtimeComputeClient) GetFirmwareBundle(ctx context.Context, req core.GetFirmwareBundleRequest) (core.GetFirmwareBundleResponse, error) {
	client, err := c.getClient()
	if err != nil {
		return core.GetFirmwareBundleResponse{}, err
	}
	return client.GetFirmwareBundle(ctx, req)
}
