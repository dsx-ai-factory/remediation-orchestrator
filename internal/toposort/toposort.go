// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package toposort

import (
	"container/heap"
	"fmt"
)

// Sort returns a deterministic topological order for the given dependency
// graph. Each key is a node; its value lists the nodes it
// depends on. Dependencies not present as keys (external nodes) are ignored.
// Returns an error if a cycle exists among the keyed nodes.
func Sort(deps map[string][]string) ([]string, error) {
	inDegree := make(map[string]int, len(deps))
	dependents := make(map[string][]string, len(deps))
	for node := range deps {
		inDegree[node] = 0
	}

	for node, nodeDeps := range deps {
		for _, dep := range nodeDeps {
			if _, ok := inDegree[dep]; !ok {
				continue
			}
			dependents[dep] = append(dependents[dep], node)
			inDegree[node]++
		}
	}

	queue := make(stringMinHeap, 0, len(deps))
	for node, deg := range inDegree {
		if deg == 0 {
			queue = append(queue, node)
		}
	}
	heap.Init(&queue)

	order := make([]string, 0, len(deps))
	for len(queue) > 0 {
		node := heap.Pop(&queue).(string)
		order = append(order, node)

		for _, child := range dependents[node] {
			inDegree[child]--
			if inDegree[child] == 0 {
				heap.Push(&queue, child)
			}
		}
	}

	if len(order) != len(deps) {
		return nil, fmt.Errorf("cycle detected in dependency graph")
	}
	return order, nil
}

type stringMinHeap []string

func (h stringMinHeap) Len() int           { return len(h) }
func (h stringMinHeap) Less(i, j int) bool { return h[i] < h[j] }
func (h stringMinHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }

func (h *stringMinHeap) Push(x any) {
	*h = append(*h, x.(string))
}

func (h *stringMinHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}
