// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The BCM wrapper: cluster-manager health over the bcm module, and the
// all-clear stand-in for clusters that run no manager. The capability seam
// absorbs enablement, so planners never branch on whether a manager exists
package touchless

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/bcm"
)

type bcmModule interface {
	GetNodeStatusesByHostname(ctx workflow.Context, hostnames []string) (map[string]string, map[string]string, error)
}

type bcmHealth struct {
	bcm bcmModule
}

var _ BCMCapability = (*bcmHealth)(nil)

// NewBCMHealth wraps the cluster manager's health read for assemblies whose
// cluster enables the check
func NewBCMHealth(module bcmModule) BCMCapability {
	return &bcmHealth{bcm: module}
}

// UnavailableNodes reports the nodes that are unavailable: a node the manager
// reports as anything but up, or cannot account for at all — running work the
// manager cannot vouch for has no safe outcome
//
//workflowcheck:ignore ranges result maps only to build a keyed map; no order is observable
func (b *bcmHealth) UnavailableNodes(ctx workflow.Context, hostnames []string) (map[string]string, error) {
	if len(hostnames) == 0 {
		return nil, nil
	}
	statuses, lookupFailures, err := b.bcm.GetNodeStatusesByHostname(ctx, hostnames)
	if err != nil {
		return nil, fmt.Errorf("read BCM statuses for %d nodes: %w", len(hostnames), err)
	}
	unavailable := make(map[string]string)
	for hostname, status := range statuses {
		if status != bcm.BcmNodeStatusUp {
			unavailable[hostname] = "BCM status is " + status
		}
	}
	for hostname, cause := range lookupFailures {
		unavailable[hostname] = "BCM cannot account for the node: " + cause
	}
	return unavailable, nil
}

// NewBCMResolver decides per tick whether a spec's check_bcm can be honored.
// The nil check runs on the concrete pointer so a cluster naming no instance
// never boxes a nil *bcm.Module into an interface that compares non-nil
func NewBCMResolver(mod *bcm.Module) func(pipelineBindings) (BCMCapability, error) {
	return func(bindings pipelineBindings) (BCMCapability, error) {
		if !bindings.checkBCM {
			return AllClearBCM(), nil
		}
		if mod == nil {
			return nil, fmt.Errorf("touchless bindings enable check_bcm but this cluster names no bcm_module")
		}
		return NewBCMHealth(mod), nil
	}
}

// AllClearBCM is the stand-in for clusters without a manager: every node is
// available, no read happens. Wiring it keeps the assembly total without
// teaching the engine an enablement branch
func AllClearBCM() BCMCapability {
	return allClearBCM{}
}

type allClearBCM struct{}

var _ BCMCapability = allClearBCM{}

func (allClearBCM) UnavailableNodes(workflow.Context, []string) (map[string]string, error) {
	return nil, nil
}
