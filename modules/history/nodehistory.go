// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package history

import (
	"fmt"
	"sort"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

const (
	// Breakfix events
	ENTERED_BREAKFIX      = "ENTERED_BREAKFIX"
	DIAGNOSED             = "DIAGNOSED"
	ASSIGNED_TO_ENGINEER  = "ASSIGNED_TO_ENGINEER"
	ASSIGNED_TO_PROVIDER  = "ASSIGNED_TO_PROVIDER"
	ASSIGNED_TO_OPERATOR  = "ASSIGNED_TO_OPERATOR"
	AUTOMATED_REMEDIATION = "AUTOMATED_REMEDIATION"
	VALIDATION            = "VALIDATION"
	REPAIR                = "REPAIR"
	QUARANTINE            = "QUARANTINE"
	EXITED_BREAKFIX       = "EXITED_BREAKFIX"
	SCREENTEST            = "SCREENTEST"

	// Child workflow lifecycle events
	CHILD_WORKFLOW_SCHEDULED = "CHILD_WORKFLOW_SCHEDULED"
	CHILD_WORKFLOW_STARTED   = "CHILD_WORKFLOW_STARTED"
	CHILD_WORKFLOW_COMPLETED = "CHILD_WORKFLOW_COMPLETED"

	// Workload canary and slow-node pipeline events. Neither pipeline drains the node it hands
	// over, so Slurm holds no reason for it and these records are the only account of the hand-off.
	ROUTED_TO_POOR_PERFORMERS = "ROUTED_TO_POOR_PERFORMERS"
	SLOW_NODES_TESTING        = "SLOW_NODES_TESTING"
	SLOW_NODES_RELEASED       = "SLOW_NODES_RELEASED"
	SLOW_NODES_TEST_FAILED    = "SLOW_NODES_TEST_FAILED"
	SLOW_NODES_TEST_DISCARDED = "SLOW_NODES_TEST_DISCARDED"
	SLOW_NODES_REVIEW_PENDING = "SLOW_NODES_REVIEW_PENDING"

	// Other events
	SEEN                     = "SEEN"
	UNSEEN                   = "UNSEEN"
	GPURTM_FAILURE_PREDICTED = "GPURTM_FAILURE_PREDICTED"
)

// eventTypes is every type the node_history_event_type enum accepts. Adding one needs a schema
// migration as well; TestEveryDeclaredEventTypeCanBeWritten checks that the two agree.
var eventTypes = map[string]bool{
	ENTERED_BREAKFIX:          true,
	DIAGNOSED:                 true,
	ASSIGNED_TO_ENGINEER:      true,
	ASSIGNED_TO_PROVIDER:      true,
	ASSIGNED_TO_OPERATOR:      true,
	AUTOMATED_REMEDIATION:     true,
	VALIDATION:                true,
	REPAIR:                    true,
	QUARANTINE:                true,
	EXITED_BREAKFIX:           true,
	SCREENTEST:                true,
	CHILD_WORKFLOW_SCHEDULED:  true,
	CHILD_WORKFLOW_STARTED:    true,
	CHILD_WORKFLOW_COMPLETED:  true,
	ROUTED_TO_POOR_PERFORMERS: true,
	SLOW_NODES_TESTING:        true,
	SLOW_NODES_RELEASED:       true,
	SLOW_NODES_TEST_FAILED:    true,
	SLOW_NODES_TEST_DISCARDED: true,
	SLOW_NODES_REVIEW_PENDING: true,
	SEEN:                      true,
	UNSEEN:                    true,
	GPURTM_FAILURE_PREDICTED:  true,
}

// EventTypes returns every declared event type, sorted.
func EventTypes() []string {
	declared := make([]string, 0, len(eventTypes))
	for eventType := range eventTypes {
		declared = append(declared, eventType)
	}
	sort.Strings(declared)
	return declared
}

// ValidateEventType rejects an event type the database will not store.
//
// Postgres treats an unknown enum value as a retryable error, so left to the activity every such
// call is retried for twenty minutes before failing. Callers check first, so the mistake is
// reported at once and by name.
func ValidateEventType(eventType string) error {
	if eventTypes[eventType] {
		return nil
	}
	return fmt.Errorf("unknown node history event type %q: add it to the node_history_event_type enum in a schema migration and declare it in the history module", eventType)
}

// ValidateEventTypes is ValidateEventType over a filter list.
func ValidateEventTypes(candidates []string) error {
	for _, candidate := range candidates {
		if err := ValidateEventType(candidate); err != nil {
			return err
		}
	}
	return nil
}

type NodeHistory struct {
	ID         int               `json:"id,omitempty"`
	CreatedAt  time.Time         `json:"created_at,omitempty"`
	OccurredAt time.Time         `json:"occurred_at,omitempty"`
	Hostname   string            `json:"hostname,omitempty"`
	WorkflowID string            `json:"workflow_id,omitempty"`
	RunID      string            `json:"run_id,omitempty"`
	EventType  string            `json:"event_type,omitempty"`
	Tags       map[string]string `json:"tags,omitempty"`
	BreakfixID int               `json:"breakfix_id,omitempty"`
	ClusterID  string            `json:"cluster_id,omitempty"`
}

// HasAttrs interface implementation for scriptrt
func (nh *NodeHistory) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":          scriptrt.MakeStarValue("The ID of the history record.", nh.ID),
		"created_at":  scriptrt.MakeStarValue("The creation timestamp.", nh.CreatedAt),
		"occurred_at": scriptrt.MakeStarValue("The occurrence timestamp.", nh.OccurredAt),
		"hostname":    scriptrt.MakeStarValue("The hostname of the node.", nh.Hostname),
		"workflow_id": scriptrt.MakeStarValue("The workflow ID.", nh.WorkflowID),
		"run_id":      scriptrt.MakeStarValue("The run ID.", nh.RunID),
		"event_type":  scriptrt.MakeStarValue("The type of event.", nh.EventType),
		"tags":        scriptrt.MakeStarValue("The tags associated with this record.", nh.Tags),
		"breakfix_id": scriptrt.MakeStarValue("The breakfix ID.", nh.BreakfixID),
		"cluster_id":  scriptrt.MakeStarValue("The cluster ID.", nh.ClusterID),
	}
}

// IsAssignmentEvent returns true if this event represents an assignment to a team
func (nh *NodeHistory) IsAssignmentEvent() bool {
	return nh.EventType == ASSIGNED_TO_ENGINEER ||
		nh.EventType == ASSIGNED_TO_OPERATOR ||
		nh.EventType == ASSIGNED_TO_PROVIDER
}
