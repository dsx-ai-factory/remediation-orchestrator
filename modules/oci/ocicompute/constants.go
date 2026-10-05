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

import "time"

const (
	ModuleName               = "ocicompute"
	LegacyTemporalModuleName = "oci"

	activityModuleNameChangeID = "ocicompute-module-name-activity-types"

	// Activity names
	activityHardResetInstance                   = "hard_reset_instance"
	activityTerminateInstance                   = "terminate_instance"
	activityMarkClusterAsUnhealthy              = "mark_cluster_as_unhealthy"
	activityMarkInstanceAsUnhealthy             = "mark_instance_as_unhealthy"
	activityWaitForAvailableComputeHost         = "wait_for_available_compute_host"
	activityWaitForHealthyGpuMemoryFabric       = "wait_for_healthy_gpu_memory_fabric"
	activityGetComputeHostForInstance           = "get_compute_host_for_instance"
	activityGetInstance                         = "get_instance"
	activityGetGpuMemoryFabric                  = "get_gpu_memory_fabric"
	activityListGpuMemoryFabrics                = "list_gpu_memory_fabrics"
	activityListFirmwareBundles                 = "list_firmware_bundles"
	activityGetFirmwareBundle                   = "get_firmware_bundle"
	activityUpdateDesiredFirmwareBundleOnFabric = "update_desired_firmware_bundle_on_fabric"
	activityGetMaintenanceEvent                 = "get_maintenance_event"
	activityStartMaintenanceEvent               = "start_maintenance_event"
	activityListMaintenanceEvents               = "list_maintenance_events"
	activityWaitForMaintenanceEventState        = "wait_for_maintenance_event_state"
	activityWaitForInstanceTerminated           = "wait_for_instance_terminated"

	defaultRetryInitialSleepDuration = 5 * time.Minute

	// Wait for available compute host
	waitForAvailableComputeHostRetryMaxSleepDuration = 1 * time.Hour
	waitForAvailableComputeHostRetryMaxDuration      = 10 * time.Minute
	waitForAvailableComputeHostActivityMaxDuration   = 30 * 24 * time.Hour

	// Wait for healthy gpu memory fabric
	waitForHealthyGpuMemoryFabricRetryMaxSleepDuration = 1 * time.Hour
	waitForHealthyGpuMemoryFabricRetryMaxDuration      = 10 * time.Minute
	waitForHealthyGpuMemoryFabricActivityMaxDuration   = 30 * 24 * time.Hour

	// Wait for instance termination
	waitForInstanceTerminatedRetryMaxDuration    = 5 * time.Minute
	waitForInstanceTerminatedActivityMaxDuration = 24 * time.Hour

	// Wait for maintenance event state
	waitForMaintenanceEventStateRetryMaxSleepDuration = 1 * time.Hour
	waitForMaintenanceEventStateRetryMaxDuration      = 10 * time.Minute
	waitForMaintenanceEventStateActivityMaxDuration   = 30 * 24 * time.Hour

	// Marking instance as unhealthy
	InstanceTagComputeInstanceHostActionsKey        = "ComputeInstanceHostActions"
	InstanceTagCustomerReportedGmcStatusKey         = "CustomerReportedGmcStatus"
	InstanceTagCustomerReportedHostStatusKey        = "CustomerReportedHostStatus"
	InstanceTagCustomerReportedStatusUnhealthyValue = "unhealthy"

	// OCI API Error codes: https://docs.oracle.com/en-us/iaas/Content/API/References/apierrors.htm // oss-allow: private-surface (grandfathered)
	errorCodeNotFoundOrNotAuthorized = "NotAuthorizedOrNotFound"

	// Valid fabric recycle levels for update_desired_firmware_bundle_on_fabric (OCI MemoryFabricPreferencesDescriptor).
	validFabricRecycleLevels = "FULL_RECYCLE, SKIP_RECYCLE, OPPORTUNISTIC_FULL_RECYCLE"
)
