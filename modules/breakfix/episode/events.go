// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package episode owns repair episode rules without registering a runtime module.
// History adapters can use it while the Break-Fix workflow module is disabled.
package episode

// Existing persisted event names must remain readable across orchestration styles.
const (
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
)

// IsAssignmentEvent identifies events whose tickets participate in repair ownership.
func IsAssignmentEvent(eventType string) bool {
	return eventType == ASSIGNED_TO_ENGINEER || eventType == ASSIGNED_TO_OPERATOR || eventType == ASSIGNED_TO_PROVIDER
}
