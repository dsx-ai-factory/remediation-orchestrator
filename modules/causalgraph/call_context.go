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

// Prompt context helps cold-start classification without becoming cache identity.

func directChildFunctionNames(t *CallTreeNode, max int) []string {
	if t == nil || len(t.Children) == 0 || max <= 0 {
		return nil
	}
	capacity := len(t.Children)
	if capacity > max {
		capacity = max
	}
	names := make([]string, 0, capacity)
	for _, child := range t.Children {
		if child.FunctionName == "" {
			continue
		}
		names = append(names, child.FunctionName)
		if len(names) >= max {
			break
		}
	}
	return names
}

func previousSiblingFunctionName(t *CallTreeNode) string {
	if t == nil || t.Parent == nil {
		return ""
	}
	for i, sibling := range t.Parent.Children {
		if sibling != t {
			continue
		}
		if i == 0 {
			return ""
		}
		return t.Parent.Children[i-1].FunctionName
	}
	return ""
}

func nextSiblingFunctionName(t *CallTreeNode) string {
	if t == nil || t.Parent == nil {
		return ""
	}
	for i, sibling := range t.Parent.Children {
		if sibling != t {
			continue
		}
		if i+1 >= len(t.Parent.Children) {
			return ""
		}
		return t.Parent.Children[i+1].FunctionName
	}
	return ""
}
