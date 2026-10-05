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

	"github.com/oracle/oci-go-sdk/v65/core"
)

type ComputeClient interface {
	GetInstance(ctx context.Context, req core.GetInstanceRequest) (core.GetInstanceResponse, error)
	InstanceAction(ctx context.Context, req core.InstanceActionRequest) (core.InstanceActionResponse, error)
	UpdateInstance(ctx context.Context, req core.UpdateInstanceRequest) (core.UpdateInstanceResponse, error)
	TerminateInstance(ctx context.Context, req core.TerminateInstanceRequest) (core.TerminateInstanceResponse, error)

	ListComputeHosts(ctx context.Context, req core.ListComputeHostsRequest) (core.ListComputeHostsResponse, error)

	ListComputeGpuMemoryFabrics(ctx context.Context, req core.ListComputeGpuMemoryFabricsRequest) (core.ListComputeGpuMemoryFabricsResponse, error)
	GetComputeGpuMemoryFabric(ctx context.Context, req core.GetComputeGpuMemoryFabricRequest) (core.GetComputeGpuMemoryFabricResponse, error)
	UpdateComputeGpuMemoryFabric(ctx context.Context, req core.UpdateComputeGpuMemoryFabricRequest) (core.UpdateComputeGpuMemoryFabricResponse, error)

	GetComputeGpuMemoryCluster(ctx context.Context, req core.GetComputeGpuMemoryClusterRequest) (core.GetComputeGpuMemoryClusterResponse, error)
	UpdateComputeGpuMemoryCluster(ctx context.Context, req core.UpdateComputeGpuMemoryClusterRequest) (core.UpdateComputeGpuMemoryClusterResponse, error)

	ListInstanceMaintenanceEvents(ctx context.Context, req core.ListInstanceMaintenanceEventsRequest) (core.ListInstanceMaintenanceEventsResponse, error)
	GetInstanceMaintenanceEvent(ctx context.Context, req core.GetInstanceMaintenanceEventRequest) (core.GetInstanceMaintenanceEventResponse, error)
	UpdateInstanceMaintenanceEvent(ctx context.Context, req core.UpdateInstanceMaintenanceEventRequest) (core.UpdateInstanceMaintenanceEventResponse, error)

	ListFirmwareBundles(ctx context.Context, req core.ListFirmwareBundlesRequest) (core.ListFirmwareBundlesResponse, error)
	GetFirmwareBundle(ctx context.Context, req core.GetFirmwareBundleRequest) (core.GetFirmwareBundleResponse, error)
}
