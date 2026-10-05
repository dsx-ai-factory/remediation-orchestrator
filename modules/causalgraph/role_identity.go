// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package causalgraph

import "strings"

const observedCallPathSeparator = " -> "

type roleIdentity struct {
	FunctionName string
	Subcommand   string
	CallPath     string
}

func newRoleIdentity(functionName, subcommand, callPath string) roleIdentity {
	return roleIdentity{
		FunctionName: functionName,
		Subcommand:   subcommand,
		CallPath:     callPath,
	}
}

func (id roleIdentity) empty() bool {
	return id.FunctionName == ""
}

func (id roleIdentity) cacheable() bool {
	if id.empty() {
		return false
	}
	if id.CallPath == "" {
		return false
	}
	if strings.HasPrefix(id.FunctionName, "agent.tool.") {
		return false
	}
	return !isCommandCarrierFunction(id.FunctionName) || id.Subcommand != ""
}

func roleIdentityForTarget(t *CallTreeNode, callPathDepth int) roleIdentity {
	if t == nil || t.FunctionName == "" {
		return roleIdentity{}
	}
	subcommand := ""
	if isCommandCarrierFunction(t.FunctionName) {
		if value, ok := cacheSubcommand(t); ok {
			subcommand = value
		}
	}
	return newRoleIdentity(t.FunctionName, subcommand, observedCallPath(t, callPathDepth))
}

func roleIdentityForNode(node CausalGraphNode) roleIdentity {
	if node.Function == "" {
		return roleIdentity{}
	}
	subcommand := ""
	if isCommandCarrierFunction(node.Function) {
		subcommand = node.Subcommand
	}
	return newRoleIdentity(node.Function, subcommand, node.CallPath)
}

func observedCallPath(t *CallTreeNode, depth int) string {
	if t == nil || depth <= 0 {
		return ""
	}
	names := make([]string, 0, depth)
	for node := t; node != nil && len(names) < depth; node = node.Parent {
		if node.FunctionName != "" {
			names = append(names, node.FunctionName)
		}
	}
	for left, right := 0, len(names)-1; left < right; left, right = left+1, right-1 {
		names[left], names[right] = names[right], names[left]
	}
	return strings.Join(names, observedCallPathSeparator)
}
