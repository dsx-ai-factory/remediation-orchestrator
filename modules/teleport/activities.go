// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package teleport

import (
	"context"
	"fmt"

	"github.com/gravitational/teleport/api/client/proto"
	"github.com/gravitational/teleport/api/types"
)

// activities contains the actual logic for performing Teleport operations.
type activities struct {
	config ModuleConfig
}

// getNodesArgs are the arguments for the getNodes activity.
type getNodesArgs struct {
	Hostname string
	Labels   map[string]string
	// StartKey is the pagination cursor. Empty string for the first page.
	StartKey string
	// Limit is the maximum number of nodes to return per page.
	Limit int32
}

// getNodesResult is the result of the getNodes activity.
type getNodesResult struct {
	// Nodes is a list of Teleport nodes for this page.
	Nodes []*Node
	// NextKey is the pagination cursor for the next page. Empty if no more pages.
	NextKey string
}

const defaultPageLimit = 1000

// getNodes retrieves a single page of Teleport nodes matching the given label filters.
// Uses ListResources API for server-side label filtering.
// Pagination is handled at the workflow layer to avoid activity result size limits.
func (a *activities) getNodes(ctx context.Context, args getNodesArgs) (*getNodesResult, error) {
	authClient, err := a.config.GetAuthClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get Teleport auth client: %w", err)
	}
	defer authClient.Close()

	limit := args.Limit
	if limit <= 0 {
		limit = defaultPageLimit
	}

	req := proto.ListResourcesRequest{
		ResourceType: types.KindNode,
		Namespace:    "default",
		Limit:        limit,
		StartKey:     args.StartKey,
	}

	if args.Hostname != "" {
		req.SearchKeywords = []string{args.Hostname}
	}
	if labels := mergeLabels(a.config.Labels, args.Labels); len(labels) > 0 {
		req.Labels = labels
	}

	// Fetch a single page of resources
	resp, err := authClient.ListResources(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to list Teleport nodes: %w", err)
	}

	result := &getNodesResult{
		Nodes:   make([]*Node, 0),
		NextKey: resp.NextKey,
	}

	for _, resource := range resp.Resources {
		server, ok := resource.(types.Server)
		if !ok {
			continue
		}

		result.Nodes = append(result.Nodes, &Node{
			Name:         server.GetName(),
			Labels:       server.GetAllLabels(),
			Hostname:     server.GetHostname(),
			FriendlyName: types.FriendlyName(server),
		})
	}

	return result, nil
}

// mergeLabels combines caller-provided labels with module-configured labels.
// Configured labels take precedence so callers can narrow a query but never
// widen it beyond the configured scope.
func mergeLabels(configured, caller map[string]string) map[string]string {
	merged := make(map[string]string, len(configured)+len(caller))
	for k, v := range caller {
		merged[k] = v
	}
	for k, v := range configured {
		merged[k] = v
	}
	return merged
}
