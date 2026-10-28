// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v3

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	schemav3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

// resultHosts returns the distinct hostnames a result ran on, in first-seen
// order. A NODE target names its host directly. GPU, DPU and LINK targets are
// hardware on a host, so they count through their parent identifier. Other
// target kinds (clusters, racks, fabrics) span hosts and name none.
func resultHosts(targets []schemav3.Target) []string {
	var hosts []string
	seen := make(map[string]bool)
	add := func(h string) {
		if h != "" && !seen[h] {
			seen[h] = true
			hosts = append(hosts, h)
		}
	}
	for _, t := range targets {
		switch t.TargetType {
		case schemav3.TargetTypeNode:
			for _, id := range t.TargetIdentifiers {
				if id.TargetIDType == schemav3.TargetIDTypeHostname {
					add(id.TargetID)
				}
			}
		case schemav3.TargetTypeGPU, schemav3.TargetTypeDPU, schemav3.TargetTypeLink:
			if p := t.ParentTargetIdentifier; p != nil && p.TargetIDType == schemav3.TargetIDTypeHostname {
				add(p.TargetID)
			}
		}
	}
	return hosts
}

// resultNodes builds the node rows for a result. The result's status is
// recorded per host only when exactly one host took part: with several, the
// verdict belongs to the group and blaming each member would mark healthy
// hosts as failed.
func resultNodes(hosts []string, status string) []parser.ParsedNode {
	nodes := make([]parser.ParsedNode, 0, len(hosts))
	for _, h := range hosts {
		n := parser.ParsedNode{Hostname: h}
		if len(hosts) == 1 {
			s := status
			n.HostStatus = &s
		}
		nodes = append(nodes, n)
	}
	return nodes
}
