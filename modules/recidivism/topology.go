// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package recidivism

import "context"

// TopologyProvider is an interface for getting domain/block membership information.
// The slurm module implements this interface to provide topology-based domain discovery.
// If no TopologyProvider is available, the recidivism module falls back to hostname prefix matching.
type TopologyProvider interface {
	// GetHostnamesInDomain returns all hostnames that belong to the same domain/block
	// as the given hostname. Returns an error if the hostname is not found in any block.
	GetHostnamesInDomain(ctx context.Context, hostname string) ([]string, error)
}
