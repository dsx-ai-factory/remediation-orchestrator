// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
