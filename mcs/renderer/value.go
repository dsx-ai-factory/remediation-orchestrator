// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package renderer keeps the command contract consistent across test and service
// hosts without depending on either host's script execution runtime.
package renderer

import (
	"fmt"
	"maps"
	"slices"
	"sort"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlarkstruct"
)

// CallValue isolates renderer input from live cluster changes and gives both
// runtimes the same post-action snapshot and original command text.
// Optional node IDs restrict a shared capture to one route's declared scope.
// Nil preserves the capture; an explicit empty slice exposes no peer nodes.
func CallValue(target string, sequence int, ctx mcs.RenderContext, environment map[string]string, snapshotNodeIDs ...string) (starlark.Value, error) {
	currentNode, err := nodeValue(ctx.Node)
	if err != nil {
		return nil, err
	}
	var nodes []mcs.NodeState
	if snapshotNodeIDs == nil {
		nodes = append(nodes, ctx.Nodes()...)
	} else if len(snapshotNodeIDs) > 0 {
		selected := make(map[string]bool, len(snapshotNodeIDs))
		for _, nodeID := range snapshotNodeIDs {
			selected[nodeID] = true
		}
		for _, node := range ctx.Nodes() {
			if selected[node.ID] {
				nodes = append(nodes, node)
			}
		}
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	nodesValue := starlark.NewDict(len(nodes))
	for _, node := range nodes {
		value := currentNode
		if node.ID != ctx.Node.ID {
			value, err = nodeValue(node)
			if err != nil {
				return nil, err
			}
		}
		if setErr := nodesValue.SetKey(starlark.String(node.ID), value); setErr != nil {
			return nil, setErr
		}
	}
	env, err := stringMap(environment)
	if err != nil {
		return nil, err
	}
	env.Freeze()
	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"env":      env,
		"target":   starlark.String(target),
		"command":  starlark.String(ctx.Event.Command),
		"sequence": starlark.MakeInt(sequence),
		"mode":     starlark.String(ctx.Mode),
		"node":     currentNode,
		"nodes":    nodesValue,
		"action":   actionValue(ctx.Action),
	}), nil
}

func actionValue(action mcs.ActionResult) starlark.Value {
	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"matched":     starlark.Bool(action.Matched),
		"succeeded":   starlark.Bool(action.Succeeded),
		"outcome":     starlark.String(action.Outcome),
		"name":        starlark.String(action.Name),
		"kind":        starlark.String(action.Kind),
		"from_state":  starlark.String(action.From),
		"to_state":    starlark.String(action.To),
		"scenario_id": starlark.String(action.ScenarioID),
	})
}

func nodeValue(node mcs.NodeState) (starlark.Value, error) {
	faults := make([]starlark.Value, 0, len(node.Faults))
	for _, id := range slices.Sorted(maps.Keys(node.Faults)) {
		fault := node.Faults[id]
		metadata, err := stringMap(fault.Metadata)
		if err != nil {
			return nil, err
		}
		faults = append(faults, starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
			"id": starlark.String(fault.ID), "kind": starlark.String(fault.Kind), "component": starlark.String(fault.Component), "metadata": metadata,
		}))
	}
	details := starlark.NewDict(len(node.FailedDetails))
	for _, name := range slices.Sorted(maps.Keys(node.FailedDetails)) {
		detail := node.FailedDetails[name]
		value := starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
			"name": starlark.String(detail.Name), "error": starlark.String(detail.Error), "errors": stringList(detail.Errors), "action": starlark.String(detail.Action),
		})
		if err := details.SetKey(starlark.String(name), value); err != nil {
			return nil, err
		}
	}
	attempts := starlark.NewDict(len(node.Attempts))
	for _, name := range slices.Sorted(maps.Keys(node.Attempts)) {
		if err := attempts.SetKey(starlark.String(name), starlark.MakeInt(node.Attempts[name])); err != nil {
			return nil, err
		}
	}
	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"id":     starlark.String(node.ID),
		"serial": starlark.String(node.Serial),
		"scenario": starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
			"id": starlark.String(node.ScenarioID), "total_checks": starlark.MakeInt(node.ScenarioTotalChecks),
		}),
		"state":          starlark.String(node.State),
		"faults":         starlark.NewList(faults),
		"failing_checks": stringList(slices.Sorted(maps.Keys(node.FailingChecks))),
		"failed_details": details,
		"attempts":       attempts,
	}), nil
}

func stringMap(values map[string]string) (*starlark.Dict, error) {
	dict := starlark.NewDict(len(values))
	for _, key := range slices.Sorted(maps.Keys(values)) {
		if err := dict.SetKey(starlark.String(key), starlark.String(values[key])); err != nil {
			return nil, err
		}
	}
	return dict, nil
}

// Response keeps common output-field validation identical for static responses
// and embedded or standalone callbacks.
func Response(value starlark.Value) (mcs.CommandResponse, error) {
	fields, ok := value.(*starlark.Dict)
	if !ok {
		return mcs.CommandResponse{}, fmt.Errorf("response must be a dict, got %s", value.Type())
	}
	var response mcs.CommandResponse
	for key, field := range fields.Entries() {
		ok := true
		var err error
		switch key {
		case starlark.String("stdout"):
			response.Stdout, ok = starlark.AsString(field)
		case starlark.String("stderr"):
			response.Stderr, ok = starlark.AsString(field)
		case starlark.String("exit_code"):
			response.ExitCode, err = starlark.AsInt32(field)
		default:
			err = fmt.Errorf("unknown response field %s", key)
		}
		if !ok {
			err = fmt.Errorf("response field %s has type %s", key, field.Type())
		}
		if err != nil {
			return mcs.CommandResponse{}, err
		}
	}
	return response, nil
}

// Call keeps None fall-through and response validation identical regardless of
// which host supplies the Starlark thread.
func Call(thread *starlark.Thread, handler starlark.Callable, call starlark.Value) (mcs.CommandResponse, bool, error) {
	value, err := starlark.Call(thread, handler, starlark.Tuple{call}, nil)
	if err != nil {
		return mcs.CommandResponse{}, false, err
	}
	if value == starlark.None {
		return mcs.CommandResponse{}, false, nil
	}
	if _, ok := value.(*starlark.Dict); !ok {
		return mcs.CommandResponse{}, false, fmt.Errorf("handler must return a dict or None, got %s", value.Type())
	}
	response, err := Response(value)
	return response, err == nil, err
}

func stringList(values []string) *starlark.List {
	list := make([]starlark.Value, len(values))
	for i, value := range values {
		list[i] = starlark.String(value)
	}
	return starlark.NewList(list)
}
