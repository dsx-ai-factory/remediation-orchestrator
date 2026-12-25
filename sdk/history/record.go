// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package history provides tenant-scoped node-event persistence without registering
// workflow activities or assigning repair episodes.
package history

import "time"

// Shared node history event names.
const (
	// Node presence events
	SEEN   = "SEEN"
	UNSEEN = "UNSEEN"

	// Child workflow lifecycle events
	CHILD_WORKFLOW_SCHEDULED = "CHILD_WORKFLOW_SCHEDULED"
	CHILD_WORKFLOW_STARTED   = "CHILD_WORKFLOW_STARTED"
	CHILD_WORKFLOW_COMPLETED = "CHILD_WORKFLOW_COMPLETED"
)

// Record preserves the existing node_history shape for storage and JSON callers.
// BreakfixID is an optional association supplied by the caller; storage does not
// allocate or infer it. ClusterID is retained only for existing records and APIs.
type Record struct {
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
