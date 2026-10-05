// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package core

import (
	"go.temporal.io/sdk/client"
)

// ScheduleProvider is implemented by modules that declare Temporal schedules.
// Modules return schedule options as pure data; the moduleloader creates them post-construction.
//
// taskQueue is passed in by the moduleloader rather than being set by modules directly.
// Modules know the shape of their workload but not what task queues exist or how they're
// configured. The moduleloader owns that infrastructure concern and resolves it on behalf
// of the module.
//
// If task queues diverge in the future (e.g. heavy-compute vs fast-scheduling queues),
// this could evolve so that modules express workload intent and the moduleloader resolves
// that intent to a concrete queue.
type ScheduleProvider interface {
	ScheduleSpecs(taskQueue string) []client.ScheduleOptions
}

// EntrypointSyncResult contains the outcome of syncing entrypoint schedules.
type EntrypointSyncResult struct {
	ScheduleIDs []string
	Errors      []string
}
