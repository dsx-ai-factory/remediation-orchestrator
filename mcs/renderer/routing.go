// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package renderer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
	"github.com/dsx-ai-factory/remediation-orchestrator/mcs/simcore"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// Runner lets each host serialize its own Starlark values and configure threads
// without maintaining a separate renderer dispatch implementation.
type Runner func(name string, call func(*starlark.Thread) error) error

// Table shares registration and command ordering across renderer hosts so a
// bundle observes the same routing, snapshots and failures in tests and services.
type Table struct {
	cluster *mcs.ClusterState
	mu      sync.Mutex
	routes  map[string]map[string]*route
}

type route struct {
	handler         starlark.Callable
	snapshotNodeIDs []string
	sequence        int
	tail            chan struct{}
}

type invocationRoute struct {
	route     *route
	substring string
	sequence  int
	after     <-chan struct{}
}

// Invocation reserves every candidate before effects run so overlapping grouped
// commands cannot acquire their queues in opposite orders.
type Invocation struct {
	routes []invocationRoute
	done   chan struct{}
}

// NewTable scopes registrations to one cluster's node IDs and serials.
func NewTable(cluster *mcs.ClusterState) *Table {
	return &Table{cluster: cluster, routes: map[string]map[string]*route{}}
}

// HasRoutes avoids capturing SSH environments when no renderer can consume them.
func (t *Table) HasRoutes() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.routes) != 0
}

// OnRender validates the same registration contract in each host. Lifecycle
// restrictions, such as registering only during configure, belong to the host.
func (t *Table) OnRender(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var target, substring string
	var handler starlark.Callable
	var nodes starlark.Value = starlark.None
	if err := starlark.UnpackArgs("mcs.on_render", args, kwargs, "node", &target, "substring", &substring, "handler", &handler, "nodes?", &nodes); err != nil {
		return nil, err
	}
	node := RouteTarget(t.cluster, target)
	if node != mcs.ControlNodeName {
		if _, ok := t.cluster.ResolveNodeID(node); !ok {
			return nil, fmt.Errorf("MCS node %q not found", target)
		}
	}
	if substring == "" {
		return nil, errors.New("mcs.on_render needs a non-empty substring")
	}
	var snapshotNodeIDs []string
	if nodes != starlark.None {
		list, ok := nodes.(*starlark.List)
		if !ok {
			return nil, fmt.Errorf("mcs.on_render: nodes must be a list or None, got %s", nodes.Type())
		}
		// Preserve an explicit empty scope and detach it from caller mutations.
		snapshotNodeIDs = make([]string, 0, list.Len())
		seen := make(map[string]bool, list.Len())
		for i := range list.Len() {
			target, ok := starlark.AsString(list.Index(i))
			if !ok {
				return nil, fmt.Errorf("mcs.on_render: nodes[%d] must be a string, got %s", i, list.Index(i).Type())
			}
			nodeID, ok := t.cluster.ResolveNodeID(target)
			if !ok {
				return nil, fmt.Errorf("mcs.on_render: nodes[%d]: MCS node %q not found", i, target)
			}
			if !seen[nodeID] {
				snapshotNodeIDs = append(snapshotNodeIDs, nodeID)
				seen[nodeID] = true
			}
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.routes[node] == nil {
		t.routes[node] = map[string]*route{}
	}
	ready := make(chan struct{})
	close(ready)
	t.routes[node][substring] = &route{handler: handler, snapshotNodeIDs: snapshotNodeIDs, tail: ready}
	return starlark.None, nil
}

// Reserve keeps sequence numbers and effects in selection order. An override
// pattern lets pre-action static responses win without consuming renderer turns.
// An empty override pattern leaves selection entirely to the renderer table.
func (t *Table) Reserve(target, command, overridePattern string) *Invocation {
	t.mu.Lock()
	defer t.mu.Unlock()
	routes := t.routes[RouteTarget(t.cluster, target)]
	patterns := MatchingRoutePatterns(command, routes)
	if len(patterns) == 0 || overridePattern != "" && CompareRoutePatterns(overridePattern, patterns[0]) <= 0 {
		return nil
	}
	selected := &Invocation{done: make(chan struct{})}
	for _, pattern := range patterns {
		candidate := routes[pattern]
		candidate.sequence++
		selected.routes = append(selected.routes, invocationRoute{
			route: candidate, substring: pattern, sequence: candidate.sequence, after: candidate.tail,
		})
		candidate.tail = selected.done
	}
	return selected
}

// Handle keeps queue cancellation and primitive dispatch identical in both
// hosts. A nil invocation preserves ordinary Go rendering without a snapshot.
func (i *Invocation) Handle(ctx context.Context, handler *simcore.ClusterCommandHandler, target, command string, environment map[string]string, run Runner) *simcore.CommandResult {
	if i != nil {
		defer close(i.done)
	}
	if err := ctx.Err(); err != nil {
		return &simcore.CommandResult{Stderr: err.Error() + "\n", ExitCode: 1}
	}
	if i == nil {
		return handler.HandleCommand(target, command)
	}
	for _, candidate := range i.routes {
		select {
		case <-candidate.after:
		case <-ctx.Done():
			return &simcore.CommandResult{Stderr: ctx.Err().Error() + "\n", ExitCode: 1}
		}
	}
	if err := ctx.Err(); err != nil {
		return &simcore.CommandResult{Stderr: err.Error() + "\n", ExitCode: 1}
	}
	return handler.HandleCommandWithRendererSelector(target, command, func(primitive string) (mcs.RendererFunc, []string) {
		return i.selectRenderer(ctx, target, primitive, environment, run)
	})
}

func (i *Invocation) selectRenderer(ctx context.Context, target, command string, environment map[string]string, run Runner) (mcs.RendererFunc, []string) {
	routes, nodeIDs := selectRendererRoutes(command, i.routes)
	if len(routes) == 0 {
		return nil, nil
	}
	return func(snapshot mcs.RenderContext) (mcs.CommandResponse, bool, error) {
		for _, candidate := range routes {
			var response mcs.CommandResponse
			var handled bool
			err := run("mcs.on_render "+target, func(thread *starlark.Thread) error {
				if err := ctx.Err(); err != nil {
					return callbackError(err)
				}
				call, err := CallValue(target, candidate.sequence, snapshot, environment, candidate.route.snapshotNodeIDs...)
				if err == nil {
					response, handled, err = Call(thread, candidate.route.handler, call)
				}
				if contextErr := ctx.Err(); contextErr != nil {
					err = contextErr
				}
				return callbackError(err)
			})
			if contextErr := ctx.Err(); contextErr != nil {
				err = contextErr
			}
			if err != nil {
				return mcs.CommandResponse{}, false, callbackError(err)
			}
			if handled {
				return response, true, nil
			}
		}
		return mcs.CommandResponse{}, false, nil
	}, nodeIDs
}

func (r invocationRoute) RendererScope() (string, []string) {
	return r.substring, r.route.snapshotNodeIDs
}

type callbackFailure struct{ cause error }

func (e *callbackFailure) Error() string { return "mcs.on_render: " + e.cause.Error() }
func (e *callbackFailure) Unwrap() error { return e.cause }

func callbackError(err error) error {
	if err == nil {
		return nil
	}
	var failure *callbackFailure
	if errors.As(err, &failure) {
		return err
	}
	var eval *starlark.EvalError
	if errors.As(err, &eval) {
		err = errors.New(eval.Backtrace())
	}
	return &callbackFailure{cause: err}
}

// RouteTarget keeps bridge aliases and serials consistent across renderer hosts.
// Real nodes take precedence over the bridge's default target names.
func RouteTarget(cluster *mcs.ClusterState, target string) string {
	if node, ok := cluster.ResolveNodeID(target); ok {
		return node
	}
	switch target {
	case "", "default", "unknown", simcore.ControlNode:
		return simcore.ControlNode
	default:
		return target
	}
}

// CompareRoutePatterns avoids map-order-dependent matches in either host.
func CompareRoutePatterns(left, right string) int {
	if len(left) != len(right) {
		return len(right) - len(left)
	}
	return strings.Compare(left, right)
}

// MatchingRoutePatterns establishes the same precedence before queues are reserved.
func MatchingRoutePatterns[T any](command string, routes map[string]T) []string {
	var patterns []string
	for pattern := range routes {
		if strings.Contains(command, pattern) {
			patterns = append(patterns, pattern)
		}
	}
	slices.SortFunc(patterns, CompareRoutePatterns)
	return patterns
}

type rendererRoute interface {
	RendererScope() (string, []string)
}

// selectRendererRoutes limits each primitive's snapshot to its matching routes.
// Queue reservations retain their original precedence and are never repeated.
func selectRendererRoutes[T rendererRoute](command string, candidates []T) ([]T, []string) {
	var routes []T
	nodeIDs := []string{}
	allNodes := false
	for _, candidate := range candidates {
		pattern, nodes := candidate.RendererScope()
		if !strings.Contains(command, pattern) {
			continue
		}
		routes = append(routes, candidate)
		if nodes == nil {
			allNodes = true
		} else {
			nodeIDs = append(nodeIDs, nodes...)
		}
	}
	if len(routes) == 0 {
		return nil, nil
	}
	if allNodes {
		return routes, nil
	}
	slices.Sort(nodeIDs)
	return routes, slices.Compact(nodeIDs)
}
