// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// The shared range parser skips empty items. A reset must reject a partial list.
var emptyPhaseResetItem = regexp.MustCompile(`(^|,|\[)\s*(,|\]|$)`)

func phaseResetHostnames(nodeList string) ([]string, error) {
	if emptyPhaseResetItem.MatchString(nodeList) {
		return nil, fmt.Errorf("node_list must contain hostnames without empty elements")
	}
	hosts, _, err := pipeline.ExpandPipelineEligibleNodeFilter(nodeList)
	if err != nil {
		return nil, fmt.Errorf("invalid node_list: %w", err)
	}
	if len(hosts) == 0 {
		return nil, fmt.Errorf("node_list must select at least one hostname")
	}
	slices.Sort(hosts)
	return slices.Compact(hosts), nil
}

func (m *Module) phaseResetSelection(ctx workflow.Context, nodeList string) ([]pipeline.PhaseResetTarget, []pipeline.PhaseResetDomain, error) {
	hosts, err := phaseResetHostnames(nodeList)
	if err != nil {
		return nil, nil, err
	}
	ids, byID, missing, err := m.resolveResetTargets(ctx, hosts)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve reset targets: %w", err)
	}
	if len(missing) > 0 {
		return nil, nil, fmt.Errorf("hostnames missing from node registry: %s", strings.Join(missing, ", "))
	}
	if len(ids) != len(byID) {
		for i, id := range ids {
			if byID[id] != hosts[i] {
				return nil, nil, fmt.Errorf("hostnames %q and %q resolve to the same node ID %q", hosts[i], byID[id], id)
			}
		}
	}
	membership, err := m.phaseResetDomainsFn(ctx, hosts).Get(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve reset domains: %w", err)
	}
	targets := make([]pipeline.PhaseResetTarget, 0, len(ids))
	for _, id := range ids {
		host := byID[id]
		targets = append(targets, pipeline.PhaseResetTarget{Hostname: host, DatacenterNodeID: id, Domain: membership.DomainByHostname[host]})
	}
	return targets, membership.Domains, nil
}
