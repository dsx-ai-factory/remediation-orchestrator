// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	v3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
	"github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/validator"
)

var dispatchSchema = validator.NewValidator(validator.NewEmbeddedDispatchSchemaLoader())

// DispatchContractLaunchArg is the launch argument a dispatch validator
// receives its contract in; the launcher that fills it and the run that reads
// it back must agree on the name
const DispatchContractLaunchArg = "dispatch_contract"

// DispatchNode is one dispatch target by both of its names, so results can be
// matched back whether a framework reports the hostname or the registry ID.
type DispatchNode struct {
	Hostname         string
	DatacenterNodeID string
}

// DispatchInvocation is one test a dispatch asks for and the bar it is held to
type DispatchInvocation struct {
	TestEntryPoint v3.TestEntryPoint
	Criteria       []v3.Criterion
}

// DispatchContractInput is everything a dispatch contract depends on. It is
// plain data so the contract is a pure function of it: a replay that supplies
// the same input sends the same bytes
type DispatchContractInput struct {
	Metadata       *v3.Metadata
	RunID          string
	LaunchSequence uint64
	SentAt         time.Time
	SuiteName      string
	Sender         string
	Nodes          []DispatchNode
	Invocations    []DispatchInvocation
}

// BuildDispatchContract encodes a test invocation message for one launch.
// References and criteria were validated at the spec boundary; identity, nodes,
// sender and send time are supplied only at launch and must still be checked here
func BuildDispatchContract(input DispatchContractInput) (string, error) {
	if input.SentAt.IsZero() {
		return "", fmt.Errorf("dispatch launch for suite %s carries no send time", input.SuiteName)
	}
	if strings.TrimSpace(input.Sender) == "" {
		return "", fmt.Errorf("dispatch launch for suite %s names no sender", input.SuiteName)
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

	if err = validateDispatchMetadata(input.Metadata); err != nil {
		return "", fmt.Errorf("build dispatch metadata for suite %s: %w", input.SuiteName, err)
	}
	targets := DispatchTargets(input.Nodes)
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
		Metadata:      input.Metadata,
		SchemaVersion: v3.SchemaVersion300,
		MessageID:     uuid.NewSHA1(launchNamespace, []byte("message")).String(),
		CorrelationID: uuid.NewSHA1(launchNamespace, []byte("correlation")).String(),
		Kind:          v3.DispatchKindTestInvocation,
		Sender:        input.Sender,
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

func validateDispatchMetadata(metadata *v3.Metadata) error {
	if metadata == nil {
		return nil
	}
	if err := metadata.Validate(); err != nil {
		return err
	}
	data, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	errs, err := dispatchSchema.DefinitionErrors(data, v3.SchemaVersion300, "metadata")
	if err != nil {
		return err
	}
	// Workflow callers need stable diagnostics even when multiple fields fail.
	slices.SortFunc(errs, func(a, b validator.SchemaError) int {
		if byPath := strings.Compare(a.Path, b.Path); byPath != 0 {
			return byPath
		}
		return strings.Compare(a.Message, b.Message)
	})
	return validator.SchemaFailure(errs)
}

// Each run owns its dispatch identities, so a reset's new run gets new IDs.
// The sequence and purpose labels distinguish launches and IDs within a run
// without recording markers, while replay within that run keeps the same IDs.
// The label keeps its original text because changing it would change the IDs
// every recorded run replays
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

func validateDispatchNodes(nodes []DispatchNode) error {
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

// DispatchTargets names each node the way a dispatch contract does, so a
// fitness subject can be checked against the identifiers its results carry.
// Callers validate the selected nodes first so target construction cannot
// silently omit an invalid node and change the requested cohort
func DispatchTargets(nodes []DispatchNode) []v3.Target {
	nodes = slices.Clone(nodes)
	slices.SortFunc(nodes, func(a, b DispatchNode) int {
		if byHostname := strings.Compare(a.Hostname, b.Hostname); byHostname != 0 {
			return byHostname
		}
		return strings.Compare(a.DatacenterNodeID, b.DatacenterNodeID)
	})

	targets := make([]v3.Target, 0, len(nodes))
	for _, node := range nodes {
		target := v3.Target{
			TargetIdentifiers: []v3.TargetIdentifier{
				{TargetID: node.Hostname, TargetIDType: v3.TargetIDTypeHostname},
				{TargetID: node.DatacenterNodeID, TargetIDType: v3.TargetIDTypeRegistryID},
			},
			TargetType: v3.TargetTypeNode,
		}
		targets = append(targets, target)
	}
	return targets
}
