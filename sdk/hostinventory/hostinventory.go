// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package hostinventory defines the machine inventory records that inventory
// modules provide to host determination. It has no dependencies, so providers
// and consumers can share it without depending on each other.
package hostinventory

import (
	"context"
	"fmt"
	"maps"
	"slices"
)

// HostSummary is the inventory view of a machine that is not managed through Slurm.
//
// Status uses the machine inventory vocabulary that host determination classifies:
// Initializing, Ready, Reset, Maintenance, InUse, Error, Decommissioned or Unknown.
// Providers with a different vocabulary must translate into these values; any
// other value is classified as broken and unassigned. IsRequestRepair means the
// inventory asks automation to take the machine over for repair, regardless of Status.
type HostSummary struct {
	// ClusterID carries the inventory site name that host determination still uses
	// to join broken-node history and to label its metrics. It moved here unchanged
	// from the forge summary type and goes away with the cluster_id sunset.
	ClusterID          string
	Hostname           string
	IsRequestRepair    bool
	IsUnderMaintenance bool
	HasInstance        bool
	Status             string
	Model              string
	CountGPUs          int
}

// Provider supplies machine inventory records for host determination.
type Provider interface {
	HostSummaries(ctx context.Context) ([]HostSummary, error)
}

var providers = map[string]bool{}

// RegisterProvider records that the module named name implements Provider, so
// a consumer can load it without naming it. Inventory modules call it from an
// init function. A second registration for the same name panics.
func RegisterProvider(name string) {
	if providers[name] {
		panic(fmt.Sprintf("hostinventory: provider %q registered twice", name))
	}
	providers[name] = true
}

// Providers returns the registered provider module names in sorted order.
func Providers() []string {
	return slices.Sorted(maps.Keys(providers))
}
