// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package render

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

type nodeRegistryEntry struct {
	DatacenterNodeID string            `json:"datacenter_node_id"`
	ClusterID        string            `json:"cluster_id"`
	Hostname         string            `json:"hostname"`
	IP               string            `json:"ip"`
	UpdatedAt        string            `json:"updated_at"`
	Identifiers      map[string]string `json:"identifiers"`
	Tags             []string          `json:"tags"`
}

func renderNodeRegistryJSON(ctx mcs.RenderContext) (string, error) {
	afterNodeID, limit, err := parseNodeRegistryPageArgs(ctx.Event.Command)
	if err != nil {
		return "", err
	}

	now := ctx.Now.Format(time.RFC3339)
	nodes, start := ctx.NodesPage(afterNodeID, limit)

	entries := make([]nodeRegistryEntry, 0, len(nodes))
	for i, node := range nodes {
		index := start + i
		entries = append(entries, nodeRegistryEntry{
			DatacenterNodeID: node.DatacenterNodeID(),
			ClusterID:        ctx.ClusterID,
			Hostname:         node.ID,
			// Unique per node: duplicate live IPs within a cluster violate the
			// registry's (cluster_id, ip, version) uniqueness and force endless
			// cross-node re-versioning in its change detection.
			IP:          fmt.Sprintf("10.0.%d.%d", (index+1)/256, (index+1)%256),
			UpdatedAt:   now,
			Identifiers: map[string]string{},
			Tags:        []string{},
		})
	}
	data, err := json.Marshal(entries)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func parseNodeRegistryPageArgs(command string) (string, int, error) {
	fields := strings.Fields(command)
	commandIndex := -1
	for i, field := range fields {
		if field == "mcs-list-nodes" {
			commandIndex = i
			break
		}
	}
	if commandIndex == -1 {
		return "", 0, fmt.Errorf("mcs-list-nodes command not found")
	}

	var afterNodeID string
	limit := 0
	for i := commandIndex + 1; i < len(fields); i++ {
		switch fields[i] {
		case "--after-node-id":
			i++
			if i >= len(fields) {
				return "", 0, fmt.Errorf("--after-node-id requires a value")
			}
			afterNodeID = fields[i]
		case "--limit":
			i++
			if i >= len(fields) {
				return "", 0, fmt.Errorf("--limit requires a value")
			}
			parsedLimit, err := strconv.Atoi(fields[i])
			if err != nil || parsedLimit <= 0 {
				return "", 0, fmt.Errorf("invalid --limit %q", fields[i])
			}
			limit = parsedLimit
		default:
			return "", 0, fmt.Errorf("unknown mcs-list-nodes argument %q", fields[i])
		}
	}
	return afterNodeID, limit, nil
}
