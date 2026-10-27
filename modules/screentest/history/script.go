// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

// ScriptFunctions contains the Starlark-exposed functions for recording screentest events
type ScriptFunctions struct {
	recordEventFn temporalutil.ExecuteActivityFunc[RecordEventArgs, RecordEventResult]
}

// NewScriptFunctions creates a new ScriptFunctions instance
func NewScriptFunctions(recordEventFn temporalutil.ExecuteActivityFunc[RecordEventArgs, RecordEventResult]) *ScriptFunctions {
	return &ScriptFunctions{
		recordEventFn: recordEventFn,
	}
}

// GenerateOrchestrationID generates a unique orchestration ID based on workflow context
func GenerateOrchestrationID(ctx workflow.Context) int64 {
	// Use workflow start time as base for uniqueness
	startTime := workflow.GetInfo(ctx).WorkflowStartTime
	// Convert to Unix timestamp in nanoseconds for uniqueness
	return startTime.UnixNano()
}

// prepareScriptTags ensures tags exist and adds the is_script indicator
func prepareScriptTags(tags map[string]string) map[string]string {
	if tags == nil {
		tags = make(map[string]string)
	}
	tags["is_script"] = "true"
	return tags
}

// recordEvent is a helper that handles common recording logic
func (sf *ScriptFunctions) recordEvent(ctx workflow.Context, args RecordEventArgs) error {
	if sf.recordEventFn == nil {
		return fmt.Errorf("history recording not available (database not configured)")
	}

	// Validate event type if it's not a predefined one (like EventTypeRunning)
	if err := validateEventType(string(args.EventType)); err != nil {
		return err
	}

	// Ensure script tags are set
	args.Tags = prepareScriptTags(args.Tags)

	_, err := sf.recordEventFn(ctx, args).Get(ctx)
	return err
}

// CreateOrchestrationEvent creates and records a new screentest orchestration
func (sf *ScriptFunctions) CreateOrchestrationEvent(ctx workflow.Context, testKind string, tags map[string]string) (int64, error) {
	orchestrationID := GenerateOrchestrationID(ctx)

	err := sf.recordEvent(ctx, RecordEventArgs{
		OrchestrationID: orchestrationID,
		TestKind:        testKind,
		EventType:       EventTypeRunning,
		Tags:            tags,
	})
	if err != nil {
		return 0, err
	}
	return orchestrationID, nil
}

// RecordOrchestrationEvent records a screentest orchestration-level event from a Starlark script
func (sf *ScriptFunctions) RecordOrchestrationEvent(ctx workflow.Context, orchestrationID int64, testKind string, eventType string, tags map[string]string) error {
	return sf.recordEvent(ctx, RecordEventArgs{
		OrchestrationID: orchestrationID,
		TestKind:        testKind,
		EventType:       EventType(eventType),
		Tags:            tags,
	})
}

// CreatePhaseEvent creates and records a new phase within an orchestration
func (sf *ScriptFunctions) CreatePhaseEvent(ctx workflow.Context, orchestrationID int64, phaseNumber int, testKind string, tags map[string]string) (int, error) {
	// Validate phase number is positive
	if phaseNumber < 1 {
		return 0, fmt.Errorf("phase number must be positive, got %d", phaseNumber)
	}

	err := sf.recordEvent(ctx, RecordEventArgs{
		OrchestrationID: orchestrationID,
		PhaseNumber:     &phaseNumber,
		TestKind:        testKind,
		EventType:       EventTypeRunning,
		Tags:            tags,
	})
	if err != nil {
		return 0, err
	}
	return phaseNumber, nil
}

// RecordPhaseEvent records a screentest phase-level event from a Starlark script
func (sf *ScriptFunctions) RecordPhaseEvent(ctx workflow.Context, orchestrationID int64, phaseNumber int, phaseName string, testKind string, eventType string, tags map[string]string) error {
	// Validate phase number is positive
	if phaseNumber < 1 {
		return fmt.Errorf("phase number must be positive, got %d", phaseNumber)
	}

	return sf.recordEvent(ctx, RecordEventArgs{
		OrchestrationID: orchestrationID,
		PhaseNumber:     &phaseNumber,
		PhaseName:       &phaseName,
		TestKind:        testKind,
		EventType:       EventType(eventType),
		Tags:            tags,
	})
}

// RecordGroupEvent records a screentest group-level event from a Starlark script
func (sf *ScriptFunctions) RecordGroupEvent(ctx workflow.Context, orchestrationID int64, phaseNumber int, phaseName string, groupID string, testKind string, eventType string, hostname string, tags map[string]string) error {
	// Validate phase number is positive
	if phaseNumber < 1 {
		return fmt.Errorf("phase number must be positive, got %d", phaseNumber)
	}

	args := RecordEventArgs{
		OrchestrationID: orchestrationID,
		PhaseNumber:     &phaseNumber,
		PhaseName:       &phaseName,
		GroupID:         &groupID,
		TestKind:        testKind,
		EventType:       EventType(eventType),
		Tags:            tags,
	}

	// Only set hostname if provided
	if hostname != "" {
		args.Hostname = &hostname
	}

	return sf.recordEvent(ctx, args)
}

// validateEventType validates that the event type is one of the allowed values
func validateEventType(eventType string) error {
	switch EventType(eventType) {
	case EventTypeRunning, EventTypePassed, EventTypeFailed, EventTypeUnknown, EventTypeSkipped:
		return nil
	default:
		return fmt.Errorf("invalid event type %q: must be one of RUNNING, PASSED, FAILED, UNKNOWN, SKIPPED", eventType)
	}
}
