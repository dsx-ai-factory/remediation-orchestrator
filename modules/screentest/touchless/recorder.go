// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The recorder wrapper: makes record actions durable through the pipeline
// store's batch write. One record action is one transition/state header over
// its node set
package touchless

import (
	"encoding/json"
	"fmt"
	"slices"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// recordChunkSize bounds one write call's nodes across its records
const recordChunkSize = 1000

// recordChunkBytes bounds one write call's encoded records, because each part
// repeats its header and a reason is free text
const recordChunkBytes = 256 << 10

// pipelineRecorder implements RecorderCapability over the pipeline store
type pipelineRecorder struct {
	screentest screentestModule
	bindings   pipelineBindings
}

var _ RecorderCapability = (*pipelineRecorder)(nil)

func newPipelineRecorder(module screentestModule, bindings pipelineBindings) *pipelineRecorder {
	return &pipelineRecorder{screentest: module, bindings: bindings}
}

// recordPart is one record's header over some of its nodes
type recordPart struct {
	args           pipeline.BatchApplyNodeTransitionArgs
	transitionType pipeline.NodeTransitionType
	phase          pipeline.PhaseType
}

// RecordTransitions writes the record actions in list order, packed into few calls so a tick
// that graduates many small groups does not pay a call per record. A skipped or failed node
// errors the call: a silently missing record is a lie the projection tells forever.
//
// Records are built before any write, so a producer bug writes nothing. A failure stops the
// call: a later record can depend on an earlier one (a pass before its move), and the untried
// rest re-emits next tick
func (r *pipelineRecorder) RecordTransitions(ctx workflow.Context, pipelineRunID int64, records []PlannedAction) error {
	if changeVersion(ctx, batchedTransitionRecordsChangeID) == workflow.DefaultVersion {
		return r.recordEachTransition(ctx, pipelineRunID, records)
	}
	var chunks [][]recordPart
	var chunk []recordPart
	chunkNodes, chunkBytes := 0, 0
	closeChunk := func() {
		chunks = append(chunks, chunk)
		chunk, chunkNodes, chunkBytes = nil, 0, 0
	}
	for _, record := range records {
		header, err := r.recordHeader(pipelineRunID, record)
		if err != nil {
			return err
		}
		remaining := record.Nodes
		for len(remaining) > 0 {
			part, take, size, err := fitRecordPart(header, remaining, min(len(remaining), recordChunkSize-chunkNodes), recordChunkBytes-chunkBytes)
			if err != nil {
				return err
			}
			if take == 0 {
				if len(chunk) == 0 {
					return fmt.Errorf("record %s at phase %s does not fit one write call with a single node (%d-byte budget); refusing to send an oversized payload",
						record.TransitionType, record.Phase, recordChunkBytes)
				}
				closeChunk()
				continue
			}
			chunk = append(chunk, part)
			chunkNodes += take
			chunkBytes += size
			remaining = remaining[take:]
			if chunkNodes == recordChunkSize || chunkBytes >= recordChunkBytes {
				closeChunk()
			}
		}
	}
	if len(chunk) > 0 {
		chunks = append(chunks, chunk)
	}

	for _, parts := range chunks {
		args := pipeline.ApplyTransitionRecordsArgs{Records: make([]pipeline.BatchApplyNodeTransitionArgs, 0, len(parts))}
		for _, part := range parts {
			args.Records = append(args.Records, part.args)
		}
		result, err := r.screentest.ApplyTransitionRecords(ctx, args)
		if err != nil {
			// the error is not attributable below the call, so the message names where it starts
			nodeCount := 0
			for _, part := range parts {
				nodeCount += len(part.args.Nodes)
			}
			first := parts[0]
			return fmt.Errorf("record %s at phase %s and %d following records for %d nodes in all: %w",
				first.transitionType, first.phase, len(parts)-1, nodeCount, err)
		}
		if result == nil || len(result.Records) != len(parts) {
			return fmt.Errorf("recording %d records returned a mismatched result; refusing a producer bug", len(parts))
		}
		for i, part := range parts {
			landed := result.Records[i]
			if len(landed.SkippedHostnames) > 0 || len(landed.FailedNodes) > 0 {
				return fmt.Errorf("record %s for %d nodes at phase %s did not land for every node (skipped %v, failed %v)",
					part.transitionType, len(part.args.Nodes), part.phase, landed.SkippedHostnames, landed.FailedNodes)
			}
		}
	}
	return nil
}

// recordEachTransition replays ticks recorded before batching: one call per record chunk, so an
// unbound role refuses only once the records before it landed
func (r *pipelineRecorder) recordEachTransition(ctx workflow.Context, pipelineRunID int64, records []PlannedAction) error {
	for _, record := range records {
		header, err := r.recordHeader(pipelineRunID, record)
		if err != nil {
			return err
		}
		for chunk := range slices.Chunk(record.Nodes, recordChunkSize) {
			args := header.args
			args.Nodes = batchNodes(chunk)
			result, err := r.screentest.BatchApplyNodeTransition(ctx, args)
			if err != nil {
				return fmt.Errorf("record %s for %d nodes at phase %s: %w", record.TransitionType, len(chunk), record.Phase, err)
			}
			if result == nil {
				return fmt.Errorf("record %s at phase %s returned no result; refusing a producer bug", record.TransitionType, record.Phase)
			}
			if len(result.SkippedHostnames) > 0 || len(result.FailedNodes) > 0 {
				return fmt.Errorf("record %s at phase %s did not land for every node (skipped %v, failed %v)",
					record.TransitionType, record.Phase, result.SkippedHostnames, result.FailedNodes)
			}
		}
	}
	return nil
}

// fitRecordPart is the header over the most of nodes, up to limit, whose
// encoded part fits budget; a take of 0 means not even one node fits. The full
// limit is tried first because it fits in the common case
func fitRecordPart(header recordPart, nodes []NodeRef, limit, budget int) (recordPart, int, int, error) {
	sized := func(take int) (recordPart, int, error) {
		part := header
		part.args.Nodes = batchNodes(nodes[:take])
		size, err := encodedSize(part.args)
		return part, size, err
	}
	part, size, err := sized(limit)
	if err != nil || size <= budget {
		return part, limit, size, err
	}
	fits, low, high := 0, 1, limit-1
	for low <= high {
		mid := (low + high) / 2
		candidate, candidateSize, err := sized(mid)
		if err != nil {
			return recordPart{}, 0, 0, err
		}
		if candidateSize <= budget {
			part, size, fits, low = candidate, candidateSize, mid, mid+1
		} else {
			high = mid - 1
		}
	}
	if fits == 0 {
		return recordPart{}, 0, 0, nil
	}
	return part, fits, size, nil
}

func encodedSize(args pipeline.BatchApplyNodeTransitionArgs) (int, error) {
	encoded, err := json.Marshal(args)
	if err != nil {
		return 0, fmt.Errorf("measure record payload: %w", err)
	}
	return len(encoded), nil
}

func batchNodes(nodes []NodeRef) []pipeline.BatchNodeTransitionNode {
	out := make([]pipeline.BatchNodeTransitionNode, 0, len(nodes))
	for _, node := range nodes {
		batchNode := pipeline.BatchNodeTransitionNode{Hostname: node.Hostname}
		if node.Domain != "" {
			domain := node.Domain
			batchNode.DomainName = &domain
		}
		if node.Rack != "" {
			rack := node.Rack
			batchNode.RackName = &rack
		}
		out = append(out, batchNode)
	}
	return out
}

// recordHeader builds the transition and state a record asserts over every
// one of its nodes
func (r *pipelineRecorder) recordHeader(pipelineRunID int64, record PlannedAction) (recordPart, error) {
	nextStep := record.NextPhase
	if nextStep == "" {
		nextStep = pipeline.PhaseNone
	}
	var toReservation *string
	if record.ToRole != "" {
		reservation, release, err := r.bindings.delivery(record.ToRole)
		if err != nil {
			return recordPart{}, fmt.Errorf("record %s at phase %s names an unbound role; refusing a producer bug: %w", record.TransitionType, record.Phase, err)
		}
		// delivery to a release role adds no reservation, so its records name none
		if !release {
			toReservation = &reservation
		}
	}
	part := recordPart{
		transitionType: record.TransitionType,
		phase:          record.Phase,
		args: pipeline.BatchApplyNodeTransitionArgs{
			Transition: pipeline.NodeTransitionArgs{
				PipelineRunID:  pipelineRunID,
				TransitionType: record.TransitionType,
				Phase:          record.Phase,
				ReasonCode:     record.ReasonCode,
				ToReservation:  toReservation,
			},
			State: pipeline.NodeStateArgs{
				CurrentPhase:       record.Phase,
				CurrentPhaseStatus: record.PhaseStatus,
				NextStep:           nextStep,
			},
		},
	}
	if record.Reason != "" {
		reason := record.Reason
		part.args.Transition.Reason = &reason
	}
	return part, nil
}
