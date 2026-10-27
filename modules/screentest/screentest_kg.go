// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"log/slog"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
)

const (
	kgSystemNodeRegistry = "noderegistry"
	kgPropertyHostname   = "hostname"
)

type (
	findCurrentDatacenterNodeIDsArgs struct {
		Hostnames []string
	}
	// datacenterNodeIDKGEntry contains the KG-resolved datacenter node ID for a hostname.
	datacenterNodeIDKGEntry struct {
		DatacenterNodeID string    `json:"datacenter_node_id"`
		ValidFrom        time.Time `json:"valid_from"` // when the current hardware started using this hostname
	}
	findCurrentDatacenterNodeIDsResult struct {
		// HardwareInfo maps each input hostname to its current hardware identity and validity start time.
		HardwareInfo map[string]*datacenterNodeIDKGEntry
	}
)

// findCurrentDatacenterNodeIDs uses the knowledge graph to find the current datacenter_node_id
// for each hostname. It returns the datacenter_node_id and the time from which the current
// hardware has been using this hostname. This allows get_status() to ignore screentest results
// from before a hardware replacement.
func findCurrentDatacenterNodeIDs(ctx context.Context, kg knowledge.Graph, args findCurrentDatacenterNodeIDsArgs) (*findCurrentDatacenterNodeIDsResult, error) {
	if kg == nil {
		return &findCurrentDatacenterNodeIDsResult{}, nil
	}

	result := &findCurrentDatacenterNodeIDsResult{
		HardwareInfo: make(map[string]*datacenterNodeIDKGEntry, len(args.Hostnames)),
	}

	for _, hostname := range args.Hostnames {
		// Query for currently valid noderegistry facts that have this hostname.
		now := time.Now()
		seq, _, err := kg.Query(ctx, &knowledge.Query{
			System: kgSystemNodeRegistry,
			Properties: []knowledge.Property{
				{Type: kgPropertyHostname, Value: hostname},
			},
			ValidAt: &now,
		})
		if err != nil {
			slog.WarnContext(ctx, "KG: failed to query hostname, skipping",
				"hostname", hostname,
				"error", err,
			)
			continue
		}

		for fact, err := range seq {
			if err != nil {
				break
			}
			if fact.System != kgSystemNodeRegistry {
				continue
			}
			result.HardwareInfo[hostname] = &datacenterNodeIDKGEntry{
				DatacenterNodeID: fact.SystemKey,
				ValidFrom:        fact.ValidFrom,
			}
			break // only need the first (current) match
		}
	}

	return result, nil
}
