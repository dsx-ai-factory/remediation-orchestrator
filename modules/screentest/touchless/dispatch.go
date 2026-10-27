// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/workflow"

	v3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

const (
	dispatchContractLaunchArg = "dispatch_contract"
	dispatchSenderTouchless   = "maestro/touchless"
)

type dispatchBuildInput struct {
	RunID          string
	LaunchSequence uint64
	SentAt         time.Time
	SuiteName      string
	Nodes          []NodeRef
	Invocations    []specInvocation
}

func dispatchLaunchArgs(ctx workflow.Context, req LaunchRequest, launchableHostnames []string, launchSequence uint64) (map[string]any, error) {
	if len(req.Invocations) == 0 {
		return nil, nil
	}
	if ctx == nil {
		return nil, fmt.Errorf("dispatch launch for suite %s has no workflow context", req.SuiteName)
	}
	launchableNodes, err := dispatchLaunchableNodes(req.Nodes, launchableHostnames)
	if err != nil {
		return nil, fmt.Errorf("dispatch launch for suite %s: %w", req.SuiteName, err)
	}
	contract, err := buildDispatchContract(dispatchBuildInput{
		RunID:          workflow.GetInfo(ctx).WorkflowExecution.RunID,
		LaunchSequence: launchSequence,
		SentAt:         workflow.Now(ctx),
		SuiteName:      req.SuiteName,
		Nodes:          launchableNodes,
		Invocations:    req.Invocations,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{dispatchContractLaunchArg: contract}, nil
}

// Each run owns its dispatch identities, so a reset's new run gets new IDs.
// The sequence and purpose labels distinguish launches and IDs within a run
// without recording markers, while replay within that run keeps the same IDs.
func dispatchLaunchNamespace(runID string, launchSequence uint64) (uuid.UUID, error) {
	runNamespace, err := uuid.Parse(runID)
	if err != nil || runNamespace == uuid.Nil {
		return uuid.Nil, fmt.Errorf("dispatch requires a nonzero workflow run UUID")
	}
	if launchSequence == 0 {
		return uuid.Nil, fmt.Errorf("dispatch requires a positive launch sequence")
	}
	return uuid.NewSHA1(runNamespace, []byte("maestro/touchless/dispatch/launch/"+strconv.FormatUint(launchSequence, 10))), nil
}

func dispatchLaunchableNodes(planned []NodeRef, launchableHostnames []string) ([]NodeRef, error) {
	byHostname := make(map[string]NodeRef, len(planned))
	for _, node := range planned {
		if _, duplicate := byHostname[node.Hostname]; duplicate {
			return nil, fmt.Errorf("planned target names hostname %q twice", node.Hostname)
		}
		byHostname[node.Hostname] = node
	}
	launchable := make([]NodeRef, 0, len(launchableHostnames))
	seen := make(map[string]bool, len(launchableHostnames))
	for _, hostname := range launchableHostnames {
		if seen[hostname] {
			return nil, fmt.Errorf("can_launch returned hostname %q twice", hostname)
		}
		node, found := byHostname[hostname]
		if !found {
			return nil, fmt.Errorf("can_launch returned unplanned hostname %q", hostname)
		}
		seen[hostname] = true
		launchable = append(launchable, node)
	}
	if len(launchable) == 0 {
		return nil, fmt.Errorf("can_launch returned no target nodes")
	}
	return launchable, nil
}

// References and criteria were validated at the spec boundary; identity, nodes
// and send time are supplied only at launch and must still be checked here.
func buildDispatchContract(input dispatchBuildInput) (string, error) {
	if input.SentAt.IsZero() {
		return "", fmt.Errorf("dispatch launch for suite %s carries no send time", input.SuiteName)
	}
	if len(input.Invocations) == 0 {
		return "", fmt.Errorf("dispatch launch for suite %s carries no invocations", input.SuiteName)
	}

	if err := validateDispatchNodes(input.Nodes); err != nil {
		return "", fmt.Errorf("build dispatch targets for suite %s: %w", input.SuiteName, err)
	}
	launchNamespace, err := dispatchLaunchNamespace(input.RunID, input.LaunchSequence)
	if err != nil {
		return "", fmt.Errorf("build dispatch ids for suite %s: %w", input.SuiteName, err)
	}

	targets := buildDispatchTargets(input.Nodes)
	invocations := make([]v3.Invocation, 0, len(input.Invocations))
	for i, spec := range input.Invocations {
		invocations = append(invocations, v3.Invocation{
			InvocationID:   uuid.NewSHA1(launchNamespace, []byte("invocation/"+strconv.Itoa(i))).String(),
			TestEntryPoint: spec.TestEntryPoint,
			Targets:        targets,
			Criteria:       spec.Criteria,
		})
	}

	messageJSON, err := json.Marshal(v3.TestInvocationMessage{
		SchemaVersion: v3.SchemaVersion300,
		MessageID:     uuid.NewSHA1(launchNamespace, []byte("message")).String(),
		CorrelationID: uuid.NewSHA1(launchNamespace, []byte("correlation")).String(),
		Kind:          v3.DispatchKindTestInvocation,
		Sender:        dispatchSenderTouchless,
		SentAt:        input.SentAt.UTC().Format(time.RFC3339Nano),
		TestInvocation: v3.TestInvocationBody{
			Invocations: invocations,
		},
	})
	if err != nil {
		return "", fmt.Errorf("encode dispatch contract for suite %s: %w", input.SuiteName, err)
	}
	return string(messageJSON), nil
}

func validateDispatchNodes(nodes []NodeRef) error {
	if len(nodes) == 0 {
		return fmt.Errorf("dispatch names no target nodes")
	}
	seen := make(map[string]bool, len(nodes))
	for _, node := range nodes {
		if strings.TrimSpace(node.Hostname) == "" {
			return fmt.Errorf("dispatch target carries no hostname")
		}
		if strings.TrimSpace(node.DatacenterNodeID) == "" {
			return fmt.Errorf("dispatch target %s carries no durable node id", node.Hostname)
		}
		key := node.Hostname + "\x00" + node.DatacenterNodeID
		if seen[key] {
			return fmt.Errorf("dispatch target %s/%s appears twice", node.Hostname, node.DatacenterNodeID)
		}
		seen[key] = true
	}
	return nil
}

// Callers validate the selected nodes first so target construction cannot
// silently omit an invalid node and change the requested cohort.
func buildDispatchTargets(nodes []NodeRef) []v3.Target {
	nodes = slices.Clone(nodes)
	slices.SortFunc(nodes, func(a, b NodeRef) int {
		if byHostname := strings.Compare(a.Hostname, b.Hostname); byHostname != 0 {
			return byHostname
		}
		return strings.Compare(a.DatacenterNodeID, b.DatacenterNodeID)
	})

	targets := make([]v3.Target, 0, len(nodes))
	for _, node := range nodes {
		targets = append(targets, v3.Target{
			TargetIdentifiers: []v3.TargetIdentifier{
				{TargetID: node.Hostname, TargetIDType: v3.TargetIDTypeHostname},
				{TargetID: node.DatacenterNodeID, TargetIDType: v3.TargetIDTypeRegistryID},
			},
			TargetType: v3.TargetTypeNode,
		})
	}
	return targets
}
