// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"encoding/json"
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
)

type getControlHostnamesArgs struct {
	config *ClusterConfig
}

type getControlHostnamesResult struct {
	hostnames []NodeHostname
}

func getControlHostnamesImpl(ctx workflow.Context, m *Module, args *getControlHostnamesArgs) (*getControlHostnamesResult, error) {
	if args.config.ControlHostnames == nil {
		return nil, fmt.Errorf("no control hostnames in configuration")
	}
	hostnames := make([]NodeHostname, len(args.config.ControlHostnames))
	for i, hostname := range args.config.ControlHostnames {
		hostnames[i] = NodeHostname(hostname)
	}
	return &getControlHostnamesResult{hostnames: hostnames}, nil
}

type getControlHostArgs struct {
	config *ClusterConfig
}

type getControlHostResult struct {
	node *noderegistry.DatacenterNode
}

func getControlHostImpl(ctx workflow.Context, m *Module, args *getControlHostArgs) (*getControlHostResult, error) {
	res, err := getControlHostnamesImpl(ctx, m, &getControlHostnamesArgs{
		config: args.config,
	})
	if err != nil {
		return nil, err
	}

	for _, hostname := range res.hostnames {
		node, err := m.nodeRegistry.GetNodeByHostname(ctx, string(args.config.ClusterID), string(hostname))
		if err != nil {
			continue
		}
		res, err := m.command.ExecuteCommand(ctx, command.ExecuteCommandArgs{
			NodeID:  node.DatacenterNodeID,
			Command: "ip",
			Args:    []string{"--json", "route"},
		})
		if err != nil {
			continue
		}

		type Route struct {
			Destination string `json:"dst"`
		}
		var routes []Route
		err = json.Unmarshal([]byte(res.Stdout), &routes)
		if err != nil {
			continue
		}
		for _, route := range routes {
			if route.Destination == args.config.BmcRoute {
				return &getControlHostResult{node: node}, nil
			}
		}
	}

	return nil, fmt.Errorf("no valid control host found")
}
